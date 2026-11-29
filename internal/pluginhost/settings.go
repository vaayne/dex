package pluginhost

import (
	"context"
	"encoding/json/v2"
	"maps"
	"slices"
	"strings"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/db/sqlc"
)

func (s *Service) ListPlugins(ctx context.Context, _ api.ListPluginsRequestObject) (api.ListPluginsResponseObject, error) {
	out := api.ListPlugins200JSONResponse{Available: s.available(), Builtins: []api.PluginPackageView{}, Installed: []api.InstalledPlugin{}}
	if s == nil {
		return out, nil
	}
	for _, name := range slices.Sorted(maps.Keys(s.builtins)) {
		out.Builtins = append(out.Builtins, s.builtins[name].view)
	}
	rows, err := s.q.ListInstalledPlugins(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		item, err := installed(sqlc.GetInstalledPluginRow(row))
		if err != nil {
			return nil, err
		}
		out.Installed = append(out.Installed, item)
	}
	return out, nil
}

func (s *Service) InspectPlugin(_ context.Context, req api.InspectPluginRequestObject) (api.InspectPluginResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("package is required")
	}
	pkg, err := s.loadPackage(*req.Body)
	return api.InspectPlugin200JSONResponse(pkg.view), err
}

func (s *Service) InstallPlugin(ctx context.Context, req api.InstallPluginRequestObject) (api.InstallPluginResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("package and permissions are required")
	}
	pkg, err := s.loadPackage(api.PluginPackageInput{Builtin: req.Body.Builtin, Package: req.Body.Package})
	if err != nil {
		return nil, err
	}
	var confirmed api.PluginPermissions
	if pkg.view.Digest != req.Body.Digest || json.Unmarshal(req.Body.Permissions, &confirmed, json.RejectUnknownMembers(true)) != nil || !samePermissions(pkg.view.Permissions, confirmed) {
		return nil, ErrConflict
	}
	got, err := s.execute(callContext(ctx, pkg.view.Manifest.Name, nil, nil), pkg.script, checkHandlers, nil, webhookTimeout)
	if err != nil {
		if isBudgetError(err) {
			return nil, err
		}
		return nil, invalid(err.Error())
	}
	var handlers struct {
		Webhook bool     `json:"webhook"`
		Poll    bool     `json:"poll"`
		Tools   []string `json:"tools"`
		Hooks   []string `json:"hooks"`
	}
	trigger := pkg.view.Manifest.Trigger
	if json.Unmarshal(got, &handlers) != nil || trigger.Webhook != nil && !handlers.Webhook || trigger.Poll != nil && !handlers.Poll {
		return nil, invalid("index.js must export a dexPlugin function for each declared trigger: webhook, poll, or both")
	}
	for _, tool := range tools(pkg.view.Manifest) {
		if !slices.Contains(handlers.Tools, tool.Name) {
			return nil, invalid("index.js must export a dexPlugin.tools function for each declared tool")
		}
	}
	if hasHook(pkg.view.Manifest) && !slices.Contains(handlers.Hooks, string(api.TaskChanged)) {
		return nil, invalid(`index.js must export dexPlugin.hooks["task.changed"] for the declared Hook`)
	}
	if hasPolicy(pkg.view.Manifest) && !slices.Contains(handlers.Hooks, string(api.ToolBefore)) {
		return nil, invalid("index.js must export dexPlugin.hooks.toolBefore for the declared Hook")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	name := pkg.view.Manifest.Name
	if err := s.q.SavePluginPackage(ctx, sqlc.SavePluginPackageParams{Name: name, Package: pkg.archive, Digest: pkg.view.Digest, Manifest: string(pkg.manifest)}); err != nil {
		return nil, err
	}
	row, err := s.q.GetInstalledPlugin(ctx, name)
	if err != nil {
		return nil, err
	}
	s.notifyTools(ctx, name)
	s.wakeHooks()
	view, err := installed(row)
	return api.InstallPlugin200JSONResponse(view), err
}

func (s *Service) SetPluginEnabled(ctx context.Context, req api.SetPluginEnabledRequestObject) (api.SetPluginEnabledResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("enabled is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := affected(s.q.SetPluginEnabled(ctx, sqlc.SetPluginEnabledParams{Name: req.Name, Enabled: flag(req.Body.Enabled)})); err != nil {
		return nil, err
	}
	s.notifyTools(ctx, req.Name)
	s.wakeHooks()
	return api.SetPluginEnabled204Response{}, nil
}

func (s *Service) SetPluginConfig(ctx context.Context, req api.SetPluginConfigRequestObject) (api.SetPluginConfigResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("config is required")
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
	if err := checkConfig(m, *req.Body); err != nil {
		return nil, invalid(err.Error())
	}
	data, err := json.Marshal(*req.Body)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := affected(q.SetPluginConfig(ctx, sqlc.SetPluginConfigParams{Name: req.Name, Config: string(data)})); err != nil {
		return nil, err
	}
	if err := q.BumpAllPluginSources(ctx, req.Name); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.wakeHooks()
	return api.SetPluginConfig204Response{}, nil
}

func (s *Service) DeletePlugin(ctx context.Context, req api.DeletePluginRequestObject) (api.DeletePluginResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.q.ListPluginSources(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	// The delete also removes the Bot choices, so read them first.
	bots, err := s.q.ListPluginBots(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := affected(s.q.WithTx(tx).DeleteInstalledPlugin(ctx, req.Name)); err != nil {
		return nil, err
	}
	changes := make(map[string]*string, len(rows))
	for _, row := range rows {
		changes[credentialName(row.ID)] = nil
	}
	if err := s.commitCredentials(tx, changes); err != nil {
		return nil, err
	}
	s.notifyBots(bots)
	return api.DeletePlugin204Response{}, nil
}

func (s *Service) ListPluginSources(ctx context.Context, req api.ListPluginSourcesRequestObject) (api.ListPluginSourcesResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, err := s.q.GetInstalledPlugin(ctx, req.Name); err != nil {
		return nil, err
	}
	rows, err := s.q.ListPluginSources(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	out := make(api.ListPluginSources200JSONResponse, 0, len(rows))
	for _, row := range rows {
		view, err := sourceView(row)
		if err != nil {
			return nil, err
		}
		out = append(out, view)
	}
	return out, nil
}

func (s *Service) GetPluginSource(ctx context.Context, req api.GetPluginSourceRequestObject) (api.GetPluginSourceResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	row, err := s.q.GetPluginSource(ctx, sqlc.GetPluginSourceParams{PluginName: req.Name, ID: req.SourceId})
	if err != nil {
		return nil, err
	}
	view, err := sourceView(row)
	return api.GetPluginSource200JSONResponse(view), err
}

func (s *Service) CreatePluginSource(ctx context.Context, req api.CreatePluginSourceRequestObject) (api.CreatePluginSourceResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("Source settings are required")
	}
	view, err := s.saveSource(ctx, req.Name, "", *req.Body)
	return api.CreatePluginSource201JSONResponse(view), err
}

func (s *Service) UpdatePluginSource(ctx context.Context, req api.UpdatePluginSourceRequestObject) (api.UpdatePluginSourceResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("Source settings are required")
	}
	view, err := s.saveSource(ctx, req.Name, req.SourceId, *req.Body)
	return api.UpdatePluginSource200JSONResponse(view), err
}

func (s *Service) DeletePluginSource(ctx context.Context, req api.DeletePluginSourceRequestObject) (api.DeletePluginSourceResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := affected(s.q.WithTx(tx).DeletePluginSource(ctx, sqlc.DeletePluginSourceParams{PluginName: req.Name, ID: req.SourceId})); err != nil {
		return nil, err
	}
	if err := s.commitCredentials(tx, map[string]*string{credentialName(req.SourceId): nil}); err != nil {
		return nil, err
	}
	s.notifyTools(ctx, req.Name)
	return api.DeletePluginSource204Response{}, nil
}

func (s *Service) SetPluginSourceSecret(ctx context.Context, req api.SetPluginSourceSecretRequestObject) (api.SetPluginSourceSecretResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil || req.Body.Value == nil || len(*req.Body.Value) > 4096 || strings.ContainsRune(*req.Body.Value, 0) {
		return nil, invalid("enter a secret up to 4096 bytes or leave it empty to clear it")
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
	if !slices.Contains(m.Config.Secrets, req.Secret) {
		return nil, invalid("the manifest does not declare this secret")
	}
	if _, err := s.q.GetPluginSource(ctx, sqlc.GetPluginSourceParams{PluginName: req.Name, ID: req.SourceId}); err != nil {
		return nil, err
	}
	values, err := s.sourceSecrets(req.SourceId)
	if err != nil {
		return nil, err
	}
	var value *string
	if *req.Body.Value == "" {
		delete(values, req.Secret)
	} else {
		values[req.Secret] = *req.Body.Value
	}
	if len(values) != 0 {
		data, err := json.Marshal(values)
		if err != nil {
			return nil, err
		}
		value = new(string(data))
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.q.WithTx(tx).BumpPluginSource(ctx, sqlc.BumpPluginSourceParams{PluginName: req.Name, ID: req.SourceId}); err != nil {
		return nil, err
	}
	return api.SetPluginSourceSecret204Response{}, s.commitCredentials(tx, map[string]*string{credentialName(req.SourceId): value})
}
