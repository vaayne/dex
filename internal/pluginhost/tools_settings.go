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

func (s *Service) ListBotPluginTools(ctx context.Context, req api.ListBotPluginToolsRequestObject) (api.ListBotPluginToolsResponseObject, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := db.RequireBotExists(ctx, s.q, req.BotId); err != nil {
		return nil, err
	}
	list, err := s.botTools(ctx, req.BotId)
	return api.ListBotPluginTools200JSONResponse(list), err
}

func (s *Service) SetBotPluginTools(ctx context.Context, req api.SetBotPluginToolsRequestObject) (api.SetBotPluginToolsResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil || req.Body.Tools == nil || !validSet(req.Body.Tools, func(ref api.BotPluginToolRef) bool {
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
	if err := db.RequireBotExists(ctx, q, req.BotId); err != nil {
		return nil, err
	}
	selected, err := selectedTools(ctx, q, req.BotId)
	if err != nil {
		return nil, err
	}
	requested := make(map[api.BotPluginToolRef]bool, len(req.Body.Tools))
	for _, ref := range req.Body.Tools {
		requested[ref] = true
	}
	for ref := range selected {
		if !requested[ref] {
			if _, err := q.DeletePluginToolGrant(ctx, sqlc.DeletePluginToolGrantParams{
				BotID: req.BotId, PluginName: ref.Plugin, ToolName: ref.Tool,
			}); err != nil {
				return nil, err
			}
		}
	}
	for _, ref := range req.Body.Tools {
		if selected[ref] {
			continue
		}
		row, err := q.GetInstalledPlugin(ctx, ref.Plugin)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, invalid("plugin " + ref.Plugin + " is not installed")
		}
		if err != nil {
			return nil, err
		}
		m, err := parseManifest([]byte(row.Manifest))
		if err != nil {
			return nil, err
		}
		if findTool(m, ref.Tool) == nil || row.ToolsEnabled == 0 {
			return nil, invalid("new grants require a tool in an enabled Tools module")
		}
		if err := q.AddBotPluginTool(ctx, sqlc.AddBotPluginToolParams{BotID: req.BotId, PluginName: ref.Plugin, ToolName: ref.Tool}); err != nil {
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
		m, err := parseManifest([]byte(row.Manifest))
		if err != nil {
			return out, err
		}
		if m.Tools == nil {
			continue
		}
		claims := permissions(m)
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
				Enabled: row.ToolsEnabled != 0, Selected: selected[ref], Permissions: *claims.Tools, Identity: identity,
			})
		}
	}
	return out, nil
}
