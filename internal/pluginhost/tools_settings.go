package pluginhost

import (
	"context"
	"database/sql"
	"errors"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func toolsCredentialName(plugin string) string { return "plugin-tools/" + plugin }

func (s *Service) pluginBotAccess(ctx context.Context, q *sqlc.Queries, botID string) error {
	if s.accountEvents == nil {
		return db.RequireBotExists(ctx, q, botID)
	}
	user := eventUser(ctx)
	if _, err := q.AccountAdminEpoch(ctx, user); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return s.accountEvents.Denied
		}
		return err
	}
	bot, err := q.GetBot(ctx, botID)
	if err != nil {
		return err
	}
	if bot.OwnerID != user || bot.DeletedAt.Valid {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Service) ListBotPluginTools(ctx context.Context, req api.ListBotPluginToolsRequestObject) (api.ListBotPluginToolsResponseObject, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.pluginBotAccess(ctx, s.q, req.BotId); err != nil {
		return nil, err
	}
	list, err := s.botTools(ctx, req.BotId)
	return api.ListBotPluginTools200JSONResponse(list), err
}

func (s *Service) SetBotPluginTools(ctx context.Context, req api.SetBotPluginToolsRequestObject) (api.SetBotPluginToolsResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil || !validSet(req.Body.Tools, func(ref api.BotPluginToolRef) bool {
		return pluginName.MatchString(ref.Plugin) && toolName.MatchString(ref.Tool)
	}) {
		return nil, invalid("list distinct plugin and tool names")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := q.LockBotWriter(ctx); err != nil {
		return nil, err
	}
	if err := s.pluginBotAccess(ctx, q, req.BotId); err != nil {
		return nil, err
	}
	selected, err := selectedTools(ctx, q, req.BotId)
	if err != nil {
		return nil, err
	}
	if expected := req.Body.Expected; expected != nil {
		if len(*expected) != len(selected) || !validSet(*expected, func(ref api.BotPluginToolRef) bool { return selected[ref] }) {
			return nil, ErrConflict
		}
	}
	for _, ref := range req.Body.Tools {
		if selected[ref] {
			delete(selected, ref)
			continue
		}
		row, err := q.GetInstalledPlugin(ctx, ref.Plugin)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, invalid("plugin " + ref.Plugin + " is not installed")
		}
		if err != nil {
			return nil, err
		}
		pkg := s.plugin(ref.Plugin)
		if pkg == nil || findTool(pkg.view.Manifest, ref.Tool) == nil || row.Enabled == 0 {
			return nil, invalid("new grants require a tool in an enabled Tools module")
		}
		n, err := q.UnblockSharedPluginTool(ctx, sqlc.UnblockSharedPluginToolParams{BotID: req.BotId, PluginName: ref.Plugin, ToolName: ref.Tool})
		if err != nil {
			return nil, err
		}
		if n != 0 {
			continue
		}
		if err := q.AddBotPluginTool(ctx, sqlc.AddBotPluginToolParams{BotID: req.BotId, PluginName: ref.Plugin, ToolName: ref.Tool}); err != nil {
			return nil, err
		}
	}
	for ref := range selected {
		if err := q.BlockSharedPluginTool(ctx, sqlc.BlockSharedPluginToolParams{BotID: req.BotId, PluginName: ref.Plugin, ToolName: ref.Tool}); err != nil {
			return nil, err
		}
		if _, err := q.DeletePluginToolGrant(ctx, sqlc.DeletePluginToolGrantParams{
			BotID: req.BotId, PluginName: ref.Plugin, ToolName: ref.Tool,
		}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.notifyBots([]string{req.BotId})
	list, err := s.botTools(ctx, req.BotId)
	return api.SetBotPluginTools200JSONResponse(list), err
}

func selectedTools(ctx context.Context, q *sqlc.Queries, botID string) (map[api.BotPluginToolRef]bool, error) {
	grants, err := q.ListBotPluginTools(ctx, botID)
	if err != nil {
		return nil, err
	}
	selected := make(map[api.BotPluginToolRef]bool, len(grants))
	for _, grant := range grants {
		selected[api.BotPluginToolRef{Plugin: grant.PluginName, Tool: grant.ToolName}] = true
	}
	return selected, nil
}

func (s *Service) botTools(ctx context.Context, botID string) (api.BotPluginToolList, error) {
	out := api.BotPluginToolList{Tools: []api.BotPluginTool{}}
	selected, err := selectedTools(ctx, s.q, botID)
	if err != nil {
		return out, err
	}
	rows, err := s.q.ListInstalledPlugins(ctx)
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		pkg := s.plugin(row.Name)
		if pkg == nil || pkg.view.Manifest.Tools == nil {
			continue
		}
		m := pkg.view.Manifest
		claims := toolPermissions(m)
		cfg, err := decodeConfig(row.ToolsConfig)
		if err != nil {
			return out, err
		}
		var identity *string
		if name, ok := cfg["identity"].(string); ok && name != "" {
			identity = new(name)
		}
		for _, tool := range m.Tools.Definitions {
			ref := api.BotPluginToolRef{Plugin: row.Name, Tool: tool.Name}
			out.Tools = append(out.Tools, api.BotPluginTool{
				Plugin: ref.Plugin, Tool: ref.Tool, Description: tool.Description,
				Enabled: row.Enabled != 0, Selected: selected[ref], Permissions: claims, Identity: identity,
			})
		}
	}
	return out, nil
}

func replaceScope(ctx context.Context, q *sqlc.Queries, m api.PluginManifest, scope api.PluginToolScope) error {
	if scope.Shared == (scope.BotId != nil) {
		return invalid("choose shared access or one Bot")
	}
	if scope.BotId != nil {
		if err := db.RequireBotExists(ctx, q, *scope.BotId); err != nil {
			return err
		}
	}
	if err := q.ClearPluginGrants(ctx, m.Name); err != nil {
		return err
	}
	if err := q.ClearSharedPluginTools(ctx, m.Name); err != nil {
		return err
	}
	for _, tool := range m.Tools.Definitions {
		if scope.Shared {
			if err := q.SharePluginTool(ctx, sqlc.SharePluginToolParams{PluginName: m.Name, ToolName: tool.Name}); err != nil {
				return err
			}
		} else if err := q.AddBotPluginTool(ctx, sqlc.AddBotPluginToolParams{PluginName: m.Name, ToolName: tool.Name, BotID: *scope.BotId}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) SetPluginToolScope(ctx context.Context, req api.SetPluginToolScopeRequestObject) (api.SetPluginToolScopeResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pkg := s.plugin(req.Name)
	if pkg == nil {
		return nil, sql.ErrNoRows
	}
	if req.Body == nil || pkg.view.Manifest.Tools == nil {
		return nil, invalid("a Tools module and scope are required")
	}
	definitions := pkg.view.Manifest.Tools.Definitions
	if len(req.Body.ExpectedTools) != len(definitions) {
		return nil, ErrConflict
	}
	for i, tool := range definitions {
		if tool.Name != req.Body.ExpectedTools[i] {
			return nil, ErrConflict
		}
	}
	old, err := s.q.ListPluginToolGrants(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	if err := s.commitWithCredentials(ctx, nil, func(q *sqlc.Queries) error {
		if _, err := q.GetInstalledPlugin(ctx, req.Name); err != nil {
			return err
		}
		return replaceScope(ctx, q, pkg.view.Manifest, api.PluginToolScope{Shared: req.Body.Shared, BotId: req.Body.BotId})
	}); err != nil {
		return nil, err
	}
	s.notifyGrants(old)
	s.notifyTools(ctx, req.Name)
	view, err := s.installedByName(ctx, req.Name)
	return api.SetPluginToolScope200JSONResponse(view), err
}
