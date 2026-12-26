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
	out := api.ListPlugins200JSONResponse{Available: s.available(), Builtins: []api.PluginPackageView{}, Installed: []api.InstalledPlugin{}, Reloads: []api.PluginReloadStatus{}}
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
		pkg := s.plugin(row.Name)
		if pkg == nil {
			continue
		}
		item, err := s.installed(ctx, row, pkg)
		if err != nil {
			return api.ListPlugins200JSONResponse{}, err
		}
		out.Installed = append(out.Installed, item)
	}
	for _, name := range slices.Sorted(maps.Keys(s.reloads)) {
		out.Reloads = append(out.Reloads, s.reloads[name])
	}
	return out, nil
}

func (s *Service) InstallPlugin(ctx context.Context, req api.InstallPluginRequestObject) (api.InstallPluginResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("package is required")
	}
	s.draftMu.Lock()
	defer s.draftMu.Unlock()
	pkg, err := s.loadPackage(ctx, *req.Body)
	if err != nil {
		return nil, err
	}
	name := pkg.view.Manifest.Name
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Body.Files != nil {
		status, err := s.installSources(ctx, pkg, *req.Body.Entry, *req.Body.Files, req.Body.ToolScope)
		if err != nil {
			return nil, err
		}
		s.reloads[name] = status
	} else if err := s.activatePackage(ctx, pkg, req.Body.ToolScope); err != nil {
		return nil, err
	}
	view, err := s.installedByName(ctx, name)
	return api.InstallPlugin200JSONResponse(view), err
}

// activatePackage publishes a validated package. The caller holds mu.
func (s *Service) activatePackage(ctx context.Context, pkg bundle, scope *api.PluginToolScope) error {
	manifest := pkg.view.Manifest
	name := manifest.Name
	grants, err := s.q.ListPluginToolGrants(ctx, name)
	if err != nil {
		return err
	}
	subscriptions, err := s.q.ListPluginEventSubscriptions(ctx, name)
	if err != nil {
		return err
	}
	var toolsSecrets, subscriptionSecrets []string
	if manifest.Tools != nil {
		toolsSecrets = manifest.Tools.Config.Secrets
	}
	if manifest.Events != nil {
		subscriptionSecrets = manifest.Events.Config.Secrets
	}
	changes := map[string]*string{}
	if err := s.pruneCredentials(ctx, changes, toolsCredentialName(name), toolsSecrets); err != nil {
		return err
	}
	for _, subscription := range subscriptions {
		if err := s.pruneCredentials(ctx, changes, credentialName(subscription.ID), subscriptionSecrets); err != nil {
			return err
		}
	}
	if err := s.commitWithCredentials(ctx, changes, func(q *sqlc.Queries) error {
		created, err := ensureInstalled(ctx, q, manifest)
		if err != nil {
			return err
		}
		if created != 0 && manifest.Tools != nil && scope != nil {
			return replaceScope(ctx, q, manifest, *scope)
		}
		shared, err := q.ListSharedPluginTools(ctx, name)
		if err != nil {
			return err
		}
		for _, tool := range shared {
			if findTool(manifest, tool) == nil {
				if err := q.UnsharePluginTool(ctx, sqlc.UnsharePluginToolParams{PluginName: name, ToolName: tool}); err != nil {
					return err
				}
			}
		}
		for _, grant := range grants {
			if findTool(manifest, grant.ToolName) != nil {
				continue
			}
			if _, err := q.DeletePluginToolGrant(ctx, sqlc.DeletePluginToolGrantParams{
				BotID: grant.BotID, PluginName: name, ToolName: grant.ToolName,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if s.builtins[name] == nil {
		s.compiled[name] = &pkg
	}
	// Include Bots whose last grant was removed by this activation.
	s.notifyGrants(grants)
	if scope != nil && len(grants) == 0 {
		s.notifyTools(ctx, name)
	}
	return nil
}

func (s *Service) pruneCredentials(ctx context.Context, changes map[string]*string, key string, declared []string) error {
	values, err := s.pluginCredentials(ctx, key)
	if err != nil {
		return err
	}
	before := len(values)
	maps.DeleteFunc(values, func(name, _ string) bool { return !slices.Contains(declared, name) })
	if len(values) < before {
		changes[key], err = encodeCredentials(values)
	}
	return err
}

func (s *Service) installedByName(ctx context.Context, name string) (api.InstalledPlugin, error) {
	row, err := s.q.GetInstalledPlugin(ctx, name)
	if err != nil {
		return api.InstalledPlugin{}, err
	}
	pkg := s.plugin(name)
	if pkg == nil {
		return api.InstalledPlugin{}, sql.ErrNoRows
	}
	return s.installed(ctx, row, pkg)
}

func (s *Service) SetPluginEnabled(ctx context.Context, req api.SetPluginEnabledRequestObject) (api.SetPluginEnabledResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("enabled status is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.plugin(req.Name) == nil {
		return nil, sql.ErrNoRows
	}
	if err := affected(s.q.SetPluginEnabled(ctx, sqlc.SetPluginEnabledParams{Name: req.Name, Enabled: flag(req.Body.Enabled)})); err != nil {
		return nil, err
	}
	s.notifyTools(ctx, req.Name)
	view, err := s.installedByName(ctx, req.Name)
	return api.SetPluginEnabled200JSONResponse(view), err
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
	subscriptions, err := s.q.ListPluginEventSubscriptions(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	grants, err := s.q.ListPluginToolGrants(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	changes := map[string]*string{toolsCredentialName(req.Name): nil}
	for _, subscription := range subscriptions {
		changes[credentialName(subscription.ID)] = nil
	}
	if _, err := s.q.GetInstalledPlugin(ctx, req.Name); err != nil {
		if _, tracked := s.reloads[req.Name]; !errors.Is(err, sql.ErrNoRows) || !tracked {
			return nil, err
		}
	}
	if err := s.removeSourceFiles(req.Name); err != nil {
		return nil, err
	}
	committed := false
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
	delete(s.compiled, req.Name)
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
	pkg := s.plugin(req.Name)
	if pkg == nil {
		return nil, sql.ErrNoRows
	}
	m := pkg.view.Manifest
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

func ensureInstalled(ctx context.Context, q *sqlc.Queries, m api.PluginManifest) (int64, error) {
	created, err := q.EnsureInstalledPlugin(ctx, m.Name)
	if err == nil && created != 0 && m.Native != nil && !m.Native.DefaultEnabled {
		err = affected(q.SetPluginEnabled(ctx, sqlc.SetPluginEnabledParams{Name: m.Name, Enabled: 0}))
	}
	return created, err
}
