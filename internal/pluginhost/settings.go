package pluginhost

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func (s *Service) ListPlugins(ctx context.Context, _ api.ListPluginsRequestObject) (api.ListPluginsResponseObject, error) {
	return s.Catalog(ctx)
}

func (s *Service) Catalog(ctx context.Context) (api.ListPlugins200JSONResponse, error) {
	out := api.ListPlugins200JSONResponse{Available: s.available(), Builtins: []api.PluginPackageView{}, Installed: []api.InstalledPlugin{}, Drafts: []api.PluginReloadStatus{}}
	if s == nil {
		return out, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, name := range slices.Sorted(maps.Keys(s.builtins)) {
		out.Builtins = append(out.Builtins, s.builtins[name].view)
	}
	rows, err := s.q.ListInstalledPlugins(ctx)
	if err != nil {
		return api.ListPlugins200JSONResponse{}, err
	}
	for _, row := range rows {
		item, err := s.installed(ctx, sqlc.GetInstalledPluginRow(row))
		if err != nil {
			return api.ListPlugins200JSONResponse{}, err
		}
		out.Installed = append(out.Installed, item)
	}
	for _, name := range slices.Sorted(maps.Keys(s.reloads)) {
		out.Drafts = append(out.Drafts, s.reloads[name])
	}
	return out, nil
}

func (s *Service) InspectPlugin(ctx context.Context, req api.InspectPluginRequestObject) (api.InspectPluginResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("package is required")
	}
	pkg, err := s.loadPackage(ctx, *req.Body)
	return api.InspectPlugin200JSONResponse(pkg.view), err
}

func (s *Service) InstallPlugin(ctx context.Context, req api.InstallPluginRequestObject) (api.InstallPluginResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("package and permissions are required")
	}
	input := api.PluginPackageInput{Builtin: req.Body.Builtin, Entry: req.Body.Entry, Files: req.Body.Files}
	pkg, err := s.loadPackage(ctx, input)
	if err != nil {
		return nil, err
	}
	if pkg.view.Digest != req.Body.Digest || !samePermissions(pkg.view.Permissions, req.Body.Permissions) {
		return nil, ErrConflict
	}
	if input.Files != nil {
		s.draftMu.Lock()
		defer s.draftMu.Unlock()
		if s.sourceRoot != nil {
			view, err := s.installSources(ctx, pkg, *input.Entry, *input.Files)
			return api.InstallPlugin200JSONResponse(view), err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.activatePackage(ctx, pkg); err != nil {
		return nil, err
	}
	view, err := s.installedByName(ctx, pkg.view.Manifest.Name)
	return api.InstallPlugin200JSONResponse(view), err
}

// activatePackage switches the approved snapshot. The caller holds s.mu.
func (s *Service) activatePackage(ctx context.Context, pkg bundle) error {
	m := pkg.view.Manifest
	previous, err := s.q.GetInstalledPlugin(ctx, m.Name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	update := sqlc.SavePluginPackageParams{Name: m.Name, Package: []byte{}, Script: pkg.script, Digest: pkg.view.Digest, Manifest: string(pkg.manifest)}
	var old api.PluginManifest
	if err == nil {
		old, err = parseManifest([]byte(previous.Manifest))
		if err != nil {
			return err
		}
	}
	oldPermissions := permissions(old)
	bumpGeneration := previous.Name != "" && (!samePermissions(pkg.view.Permissions, oldPermissions) || sourceHandlers(m) != sourceHandlers(old))
	if m.Sources != nil && subsetSources(pkg.view.Permissions, oldPermissions) &&
		(m.Sources.Webhook == nil || old.Sources.Webhook != nil) &&
		(m.Sources.Poll == nil || old.Sources.Poll != nil) {
		update.SourcesEnabled = previous.SourcesEnabled
	}
	if m.Tools != nil && subsetTools(pkg.view.Permissions, oldPermissions) {
		update.ToolsEnabled = previous.ToolsEnabled
	}
	grants, err := s.q.ListPluginToolGrants(ctx, m.Name)
	if err != nil {
		return err
	}
	changes := map[string]*string{}
	if old.Tools != nil {
		var keep []string
		if m.Tools != nil {
			keep = m.Tools.Config.Secrets
		}
		if err := s.pruneCredentials(ctx, changes, toolsCredentialName(m.Name), old.Tools.Config.Secrets, keep); err != nil {
			return err
		}
	}
	if old.Sources != nil {
		var keep []string
		if m.Sources != nil {
			keep = m.Sources.Config.Secrets
		}
		if !subset(old.Sources.Config.Secrets, keep) {
			sources, err := s.q.ListPluginSources(ctx, m.Name)
			if err != nil {
				return err
			}
			for _, source := range sources {
				if err := s.pruneCredentials(ctx, changes, credentialName(source.ID), old.Sources.Config.Secrets, keep); err != nil {
					return err
				}
			}
		}
	}
	err = s.commitWithCredentials(ctx, changes, func(q *sqlc.Queries) error {
		if err := q.SavePluginPackage(ctx, update); err != nil {
			return err
		}
		if bumpGeneration {
			if err := q.BumpPluginGeneration(ctx, m.Name); err != nil {
				return err
			}
		}
		for _, grant := range grants {
			if pkg.view.Permissions.Tools == nil || !slices.Contains(pkg.view.Permissions.Tools.Tools, grant.ToolName) {
				if _, err := q.DeletePluginToolGrant(ctx, sqlc.DeletePluginToolGrantParams{
					PluginName: m.Name, ToolName: grant.ToolName, BotID: grant.BotID,
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.notifyGrants(grants)
	return nil
}

func (s *Service) installedByName(ctx context.Context, name string) (api.InstalledPlugin, error) {
	row, err := s.q.GetInstalledPlugin(ctx, name)
	if err != nil {
		return api.InstalledPlugin{}, err
	}
	return s.installed(ctx, row)
}

func (s *Service) SetPluginModuleEnabled(ctx context.Context, req api.SetPluginModuleEnabledRequestObject) (api.SetPluginModuleEnabledResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("enabled status and digest are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, err := s.q.GetInstalledPlugin(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	if row.Digest != req.Body.Digest {
		return nil, ErrConflict
	}
	m, err := parseManifest([]byte(row.Manifest))
	if err != nil {
		return nil, err
	}
	switch string(req.Module) {
	case "sources":
		if m.Sources == nil {
			return nil, invalid("plugin has no Sources module")
		}
		err = affected(s.q.SetPluginSourcesEnabled(ctx, sqlc.SetPluginSourcesEnabledParams{Name: req.Name, Enabled: flag(req.Body.Enabled)}))
	case "tools":
		if m.Tools == nil {
			return nil, invalid("plugin has no Tools module")
		}
		err = affected(s.q.SetPluginToolsEnabled(ctx, sqlc.SetPluginToolsEnabledParams{Name: req.Name, Enabled: flag(req.Body.Enabled)}))
	default:
		return nil, invalid("module must be sources or tools")
	}
	if err != nil {
		return nil, err
	}
	// Changes to either module advance the generation in Tool grants.
	if m.Tools != nil {
		s.notifyTools(ctx, req.Name)
	}
	view, err := s.installedByName(ctx, req.Name)
	return api.SetPluginModuleEnabled200JSONResponse(view), err
}

func (s *Service) SetPluginToolsConfig(ctx context.Context, req api.SetPluginToolsConfigRequestObject) (api.SetPluginToolsConfigResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("config is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	view, err := s.installedByName(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	if view.Manifest.Tools == nil {
		return nil, invalid("plugin has no Tools module")
	}
	if err := checkConfig(view.Manifest.Tools.Config.Schema, *req.Body); err != nil {
		return nil, invalid(err.Error())
	}
	data, err := json.Marshal(*req.Body)
	if err != nil {
		return nil, err
	}
	if err := affected(s.q.SetPluginToolsConfig(ctx, sqlc.SetPluginToolsConfigParams{Name: req.Name, Config: string(data)})); err != nil {
		return nil, err
	}
	s.notifyTools(ctx, req.Name)
	view, err = s.installedByName(ctx, req.Name)
	return api.SetPluginToolsConfig200JSONResponse(view), err
}

func (s *Service) DeletePlugin(ctx context.Context, req api.DeletePluginRequestObject) (_ api.DeletePluginResponseObject, err error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if !pluginName.MatchString(req.Name) {
		return nil, invalid("invalid plugin name")
	}
	s.draftMu.Lock()
	defer s.draftMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	sources, err := s.q.ListPluginSources(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	grants, err := s.q.ListPluginToolGrants(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	changes := map[string]*string{toolsCredentialName(req.Name): nil}
	for _, source := range sources {
		changes[credentialName(source.ID)] = nil
	}
	finish, err := s.stageSourceRemoval(req.Name)
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() { err = errors.Join(err, finish(committed)) }()
	s.data.fsMu.Lock()
	defer s.data.fsMu.Unlock()
	finishData, err := s.data.stageRemoval(req.Name)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, finishData(committed)) }()
	if err := s.commitWithCredentials(ctx, changes, func(q *sqlc.Queries) error {
		deleted, err := q.DeleteInstalledPlugin(ctx, req.Name)
		if err != nil {
			return err
		}
		if _, ok := s.reloads[req.Name]; deleted == 0 && !ok {
			return sql.ErrNoRows
		}
		return nil
	}); err != nil {
		return nil, err
	}
	delete(s.reloads, req.Name)
	committed = true
	s.notifyGrants(grants)
	return api.DeletePlugin204Response{}, nil
}

func (s *Service) SetPluginToolsSecret(ctx context.Context, req api.SetPluginToolsSecretRequestObject) (api.SetPluginToolsSecretResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, err := s.q.GetInstalledPlugin(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	m, err := parseManifest([]byte(row.Manifest))
	if err != nil {
		return nil, err
	}
	if m.Tools == nil {
		return nil, invalid("plugin has no Tools module")
	}
	err = s.setCredential(ctx, toolsCredentialName(req.Name), m.Tools.Config.Secrets, req.Secret, req.Body, func(q *sqlc.Queries) error {
		return affected(q.SetPluginToolsConfig(ctx, sqlc.SetPluginToolsConfigParams{Name: req.Name, Config: row.ToolsConfig}))
	})
	if err == nil {
		s.notifyTools(ctx, req.Name)
	}
	return api.SetPluginToolsSecret204Response{}, err
}

func (s *Service) setCredential(ctx context.Context, vaultKey string, declared []string, name string, body *api.PluginSecretInput, bump func(*sqlc.Queries) error) error {
	if body == nil || body.Value == nil || len(*body.Value) > 4096 || strings.ContainsAny(*body.Value, "\x00\r\n") {
		return invalid("enter a secret up to 4096 bytes or leave it empty to clear it")
	}
	if !slices.Contains(declared, name) {
		return invalid("the module does not declare this secret")
	}
	values, err := s.pluginCredentials(ctx, vaultKey)
	if err != nil {
		return err
	}
	if *body.Value == "" {
		delete(values, name)
	} else {
		values[name] = *body.Value
	}
	encoded, err := encodeCredentials(values)
	if err != nil {
		return err
	}
	return s.commitWithCredentials(ctx, map[string]*string{vaultKey: encoded}, bump)
}

func encodeCredentials(values map[string]string) (*string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	data, err := json.Marshal(values)
	return new(string(data)), err
}

func (s *Service) pruneCredentials(ctx context.Context, changes map[string]*string, key string, old, keep []string) error {
	if subset(old, keep) {
		return nil
	}
	values, err := s.pluginCredentials(ctx, key)
	if err != nil {
		return err
	}
	maps.DeleteFunc(values, func(name, _ string) bool { return !slices.Contains(keep, name) })
	changes[key], err = encodeCredentials(values)
	return err
}

func (s *Service) ReadPluginSource(ctx context.Context, req api.ReadPluginSourceRequestObject) (api.ReadPluginSourceResponseObject, error) {
	file, err := s.ReadSourceFile(ctx, req.Params.Path)
	return api.ReadPluginSource200JSONResponse(file), err
}

func (s *Service) WritePluginSource(ctx context.Context, req api.WritePluginSourceRequestObject) (api.WritePluginSourceResponseObject, error) {
	if req.Body == nil {
		return nil, invalid("source content is required")
	}
	state, err := s.WriteSourceFile(ctx, req.Params.Path, req.Body.Content)
	return api.WritePluginSource200JSONResponse(state), err
}

func (s *Service) DeletePluginSource(ctx context.Context, req api.DeletePluginSourceRequestObject) (api.DeletePluginSourceResponseObject, error) {
	state, err := s.DeleteSourceFile(ctx, req.Params.Path)
	return api.DeletePluginSource200JSONResponse(state), err
}

func (s *Service) ApprovePluginDraft(ctx context.Context, req api.ApprovePluginDraftRequestObject) (api.ApprovePluginDraftResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil || req.Body.Digest == "" || !pluginName.MatchString(req.Name) {
		return nil, invalid("plugin name and candidate digest are required")
	}
	s.draftMu.Lock()
	defer s.draftMu.Unlock()
	if s.sourceRoot == nil {
		return nil, ErrUnavailable
	}
	state, err := s.reloadDraft(ctx, req.Name, req.Body.Digest, nil)
	return api.ApprovePluginDraft200JSONResponse(state), err
}

// DeleteManagedPlugin restricts plugin_delete to Owner-managed source.
func (s *Service) DeleteManagedPlugin(ctx context.Context, name string) error {
	if s == nil {
		return ErrUnavailable
	}
	if _, builtin := s.builtins[name]; builtin {
		return errors.New("built-in Plugins are read-only")
	}
	_, err := s.DeletePlugin(ctx, api.DeletePluginRequestObject{Name: name})
	return err
}
