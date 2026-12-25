package pluginhost

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/Pi-in-Go/PiG/ai"
	"github.com/Pi-in-Go/PiG/durable"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasktools "github.com/vaayne/dex/internal/task/tools"
	"github.com/vaayne/dex/internal/vmbudget"
)

const (
	callTool = `const r = load("request"); const f = globalThis.dexPlugin?.tools?.[r.tool];
if (typeof f !== "function") throw new Error("missing tool"); return await f(r);`
	toolTimeout    = 30 * time.Second
	maxToolContent = 64 << 10
	toolUncertain  = "The action may have run. Check the result before you try again."
	toolNotRun     = "Nothing ran."
)

type toolRequest struct {
	Tool         string            `json:"tool"`
	Args         map[string]any    `json:"args"`
	Config       api.PluginConfig  `json:"config"`
	Credentials  map[string]string `json:"credentials"`
	OperationKey string            `json:"operationKey"`
}

type toolEffect struct {
	Content *string `json:"content"`
	IsError bool    `json:"isError"`
}

// ConfigureTools binds caller validation and Bot tool catalog updates.
func (s *Service) ConfigureTools(tasks *tasktools.Service, changed func(botID string)) {
	s.taskTools, s.toolsChanged = tasks, changed
}

func (s *Service) notifyTools(ctx context.Context, plugin string) {
	grants, err := s.q.ListPluginToolGrants(ctx, plugin)
	if err != nil {
		slog.ErrorContext(ctx, "list plugin tool grants", "plugin", plugin, "error", err)
		return
	}
	s.notifyGrants(grants)
}

func (s *Service) notifyGrants(grants []sqlc.ListPluginToolGrantsRow) {
	var bots []string
	for _, grant := range grants {
		bots = append(bots, grant.BotID)
	}
	s.notifyBots(slices.Compact(bots))
}

func (s *Service) notifyBots(bots []string) {
	if s.toolsChanged == nil {
		return
	}
	for _, id := range bots {
		s.toolsChanged(id)
	}
}

// ToolExtensions shares each granted registration with native and CLI tool discovery.
func (s *Service) ToolExtensions(ctx context.Context, rt engine.ExtensionRuntime) ([]*engine.Extension, error) {
	if !s.available() || s.taskTools == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.q.ListBotToolPlugins(ctx, rt.BotID)
	if err != nil {
		return nil, err
	}
	var out []*engine.Extension
	var current *engine.Extension
	for _, row := range rows {
		pkg := s.plugin(row.Name)
		if pkg == nil {
			continue
		}
		tool := findTool(pkg.view.Manifest, row.ToolName)
		if tool == nil {
			continue
		}
		name := "plugin:" + row.Name
		if current == nil || name != current.Name {
			current = &engine.Extension{Name: name}
			out = append(out, current)
		}
		registration := &durable.ToolRegistration{
			Name: row.Name + "_" + row.ToolName, Description: tool.Description, Parameters: tool.Parameters,
			Replay: durable.ReplayUnsafe, Deferred: true,
		}
		rt.CLITools.RegisterContext(rt.BotID, registration, false, func(ctx context.Context, c engine.TaskContext, args map[string]any) (durable.ToolExecutionResult, error) {
			return s.runTool(ctx, c, pkg, row.ToolName, args)
		})
		current.Tools = append(current.Tools, registration)
	}
	return out, nil
}

func findTool(m api.PluginManifest, name string) *api.PluginToolDefinition {
	if m.Tools != nil {
		for _, tool := range m.Tools.Definitions {
			if tool.Name == name {
				return &tool
			}
		}
	}
	return nil
}

func toolResult(text string, failed bool) durable.ToolExecutionResult {
	return durable.ToolExecutionResult{
		Output:  []ai.ToolResultMessageContent{ai.TextContent{Text: text}},
		IsError: new(failed),
	}
}

func (s *Service) toolInput(ctx context.Context, grant sqlc.GetPluginToolStateParams, pkg *bundle) (api.PluginConfig, map[string]string, []fetchTarget, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.plugin(grant.PluginName) != pkg {
		return nil, nil, nil, ErrConflict
	}
	stored, err := s.q.GetPluginToolState(ctx, grant)
	if err != nil {
		return nil, nil, nil, err
	}
	module := pkg.view.Manifest.Tools
	cfg, err := decodeConfig(stored)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := checkConfig(module.Config.Schema, cfg); err != nil {
		return nil, nil, nil, err
	}
	secrets, err := s.pluginCredentials(ctx, toolsCredentialName(grant.PluginName))
	if err != nil {
		return nil, nil, nil, err
	}
	for name := range secrets {
		if !slices.Contains(module.Config.Secrets, name) {
			delete(secrets, name)
		}
	}
	targets := []fetchTarget{}
	if module.Fetch != nil {
		for _, target := range module.Fetch.Origins {
			methods := make([]string, 0, len(target.Methods))
			for _, method := range target.Methods {
				methods = append(methods, string(method))
			}
			targets = append(targets, fetchTarget{origin: target.Origin, methods: methods, credentials: module.Config.Secrets, allowPrivateNetwork: privateNetwork(module.Fetch.AllowPrivateNetwork)})
		}
	}
	return cfg, secrets, targets, nil
}

func (s *Service) runTool(ctx context.Context, call engine.TaskContext, pkg *bundle, tool string, args map[string]any) (durable.ToolExecutionResult, error) {
	callCtx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	if err := s.taskTools.CheckPluginCall(callCtx, call); err != nil {
		return toolResult("The Session or input cannot use this tool. "+toolNotRun, true), nil
	}
	plugin := pkg.view.Manifest.Name
	grant := sqlc.GetPluginToolStateParams{BotID: call.BotID, PluginName: plugin, ToolName: tool}
	cfg, secrets, targets, err := s.toolInput(callCtx, grant, pkg)
	if ctx.Err() != nil {
		return durable.ToolExecutionResult{}, ctx.Err()
	}
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, ErrConflict) {
		return toolResult("The tool grant or package changed. "+toolNotRun, true), nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "prepare plugin tool", "plugin", plugin, "tool", tool, "error", err)
		return toolResult("Dex could not prepare the plugin tool. "+toolNotRun, true), nil
	}
	if pkg == s.builtins["email"] {
		content, err := s.mailTool(callCtx, call, tool, args)
		if err != nil || len(content) > maxToolContent {
			return toolResult("Check mail access, message, arguments and Owner input.", true), nil
		}
		if _, err := s.q.GetPluginToolState(callCtx, grant); err != nil {
			return toolResult("Access changed", true), nil
		}
		return toolResult(content, false), nil
	}
	if pkg == s.builtins["rss"] {
		content, err := s.archiveTool(callCtx, call.BotID, tool, args)
		if err != nil || len(content) > maxToolContent {
			return toolResult("Archive entry unavailable", true), nil
		}
		if _, err := s.q.GetPluginToolState(callCtx, grant); err != nil {
			return toolResult("Access changed", true), nil
		}
		return toolResult(content, false), nil
	}
	data, err := json.Marshal(toolRequest{Tool: tool, Args: args, Config: cfg, Credentials: credentialHandles(secrets), OperationKey: call.Key})
	if err != nil {
		return toolResult("The arguments could not be encoded. "+toolNotRun, true), nil
	}
	info := newCallInfo(plugin, secrets, targets)
	vmCtx := context.WithValue(callCtx, callContextKey{}, info)
	raw, err := s.execute(vmCtx, pkg.script, callTool, data, toolTimeout)
	if errors.Is(err, vmbudget.ErrFull) {
		return toolResult("All plugin VM slots are busy. "+toolNotRun, true), nil
	}
	if err != nil || vmCtx.Err() != nil {
		return toolResult("Plugin execution did not complete. "+toolUncertain, true), nil
	}
	var effect toolEffect
	if len(raw) > maxToolContent*2 || json.Unmarshal(raw, &effect, json.RejectUnknownMembers(true)) != nil ||
		effect.Content == nil || len(*effect.Content) > maxToolContent {
		return toolResult("The plugin returned an invalid result. "+toolUncertain, true), nil
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, err := s.q.GetPluginToolState(callCtx, grant); err != nil || s.plugin(plugin) != pkg {
		return toolResult("The tool grant or package changed during the call. "+toolUncertain, true), nil
	}
	return toolResult(info.redact(*effect.Content), effect.IsError), nil
}
