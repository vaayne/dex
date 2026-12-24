package pluginhost

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/Pi-in-Go/PiG/ai"
	"github.com/Pi-in-Go/PiG/durable"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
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

type toolGrant struct {
	token                string
	plugin, digest, tool string
	generation           int64
}

// ConfigureTools binds the tool receipts and the reload of Bot tool catalogs.
func (s *Service) ConfigureTools(receipts *tasktools.Service, changed func(botID string)) {
	s.receipts, s.toolsChanged = receipts, changed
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
	if !s.available() || s.receipts == nil {
		return nil, nil
	}
	rows, err := s.q.ListBotToolPlugins(ctx, rt.BotID)
	if err != nil {
		return nil, err
	}
	var out []*engine.Extension
	var current *engine.Extension
	var manifest api.PluginManifest
	for _, row := range rows {
		name := "plugin:" + row.Name
		if current == nil || name != current.Name {
			manifest, err = parseManifest([]byte(row.Manifest))
			if err != nil {
				return nil, fmt.Errorf("plugin %s manifest: %w", row.Name, err)
			}
			current = &engine.Extension{Name: name}
			out = append(out, current)
		}
		tool := findTool(manifest, row.ToolName)
		if tool == nil {
			continue
		}
		grant := toolGrant{plugin: row.Name, digest: row.Digest, generation: row.Generation, token: row.GrantToken, tool: row.ToolName}
		registration := &durable.ToolRegistration{
			Name: grant.name(), Description: tool.Description, Parameters: tool.Parameters,
			Replay: durable.ReplayUnsafe, Deferred: true,
		}
		rt.CLITools.RegisterContext(rt.BotID, registration, false, func(ctx context.Context, c engine.TaskContext, args map[string]any) (durable.ToolExecutionResult, error) {
			return s.runTool(ctx, c, grant, args)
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

func (g toolGrant) name() string { return g.plugin + "_" + g.tool }

func (g toolGrant) current(ctx context.Context, q *sqlc.Queries, botID string, admission bool) (sqlc.GetPluginToolStateRow, error) {
	row, err := q.GetPluginToolState(ctx, sqlc.GetPluginToolStateParams{BotID: botID, PluginName: g.plugin, ToolName: g.tool})
	if errors.Is(err, sql.ErrNoRows) || err == nil && (row.Generation != g.generation || row.GrantToken != g.token || admission && row.Digest != g.digest) {
		return row, ErrConflict
	}
	return row, err
}

func toolResult(result tasktools.PluginResult) durable.ToolExecutionResult {
	return durable.ToolExecutionResult{
		Output:  []ai.ToolResultMessageContent{ai.TextContent{Text: result.Text}},
		IsError: new(result.IsError),
	}
}

func failedTool(text string) tasktools.PluginResult {
	return tasktools.PluginResult{Text: text, IsError: true}
}

func (s *Service) toolInput(ctx context.Context, botID string, grant toolGrant) ([]byte, api.PluginConfig, map[string]string, []fetchTarget, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, err := grant.current(ctx, s.q, botID, true)
	if err != nil {
		return nil, nil, nil, nil, false, err
	}
	script, err := s.q.GetPluginPackage(ctx, sqlc.GetPluginPackageParams{Name: grant.plugin, Digest: grant.digest})
	if err != nil {
		return nil, nil, nil, nil, false, err
	}
	manifest, err := parseManifest([]byte(state.Manifest))
	if err != nil {
		return nil, nil, nil, nil, false, err
	}
	definition := findTool(manifest, grant.tool)
	if definition == nil {
		return nil, nil, nil, nil, false, ErrConflict
	}
	always := definition.Approval != nil && *definition.Approval == api.Always
	module := manifest.Tools
	cfg, err := decodeConfig(state.ToolsConfig)
	if err != nil {
		return nil, nil, nil, nil, false, err
	}
	if err := checkConfig(module.Config.Schema, cfg); err != nil {
		return nil, nil, nil, nil, false, err
	}
	secrets, err := s.pluginCredentials(ctx, toolsCredentialName(grant.plugin))
	if err != nil {
		return nil, nil, nil, nil, false, err
	}
	for name := range secrets {
		if !slices.Contains(module.Config.Secrets, name) {
			delete(secrets, name)
		}
	}
	targets := make([]fetchTarget, 0)
	if module.Fetch != nil {
		for _, target := range module.Fetch.Origins {
			// A Tool grant does not authorize an external write. Write methods need
			// an existing Owner-authorized path before they can be used here.
			methods := make([]string, 0, len(target.Methods))
			for _, method := range target.Methods {
				if always || method == http.MethodGet || method == http.MethodHead {
					methods = append(methods, string(method))
				}
			}
			targets = append(targets, fetchTarget{origin: target.Origin, methods: methods, credentials: module.Config.Secrets, allowPrivateNetwork: privateNetwork(module.Fetch.AllowPrivateNetwork)})
		}
	}
	return script, cfg, secrets, targets, always, nil
}

func (s *Service) runTool(ctx context.Context, c engine.TaskContext, grant toolGrant, args map[string]any) (durable.ToolExecutionResult, error) {
	callCtx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	name := grant.name()
	refuse := func(reason string) (durable.ToolExecutionResult, error) {
		if ctx.Err() != nil {
			return durable.ToolExecutionResult{}, ctx.Err()
		}
		return toolResult(failedTool(reason + " " + toolNotRun)), nil
	}
	// Return a completed result before checking the current package or asking for approval.
	prior, found, err := s.receipts.PluginReceipt(callCtx, c, name)
	if err != nil {
		return refuse("The Session or input cannot use this tool.")
	}
	if found {
		return toolResult(prior), nil
	}
	script, config, secrets, targets, always, err := s.toolInput(callCtx, c.BotID, grant)
	if errors.Is(err, ErrConflict) {
		return refuse("The tool grant, package, or Tools settings changed.")
	}
	if err != nil {
		slog.ErrorContext(ctx, "prepare plugin tool", "tool", name, "error", err)
		return refuse("Dex could not prepare the plugin tool.")
	}
	data, err := json.Marshal(toolRequest{
		Tool: grant.tool, Args: args, Config: config,
		Credentials: credentialHandles(secrets), OperationKey: c.Key,
	})
	if err != nil {
		return refuse("The arguments could not be encoded.")
	}
	if always {
		if s.approveTool == nil {
			return refuse("Owner approval is unavailable.")
		}
		approved, err := s.authorizeTool(callCtx, c, grant, args)
		switch {
		case errors.Is(err, session.ErrPluginApprovalUsed):
			if prior, found, _ := s.receipts.PluginReceipt(callCtx, c, name); found {
				return toolResult(prior), nil
			}
			return toolResult(failedTool("This approval was already used. " + toolUncertain)), nil
		case errors.Is(err, ErrConflict):
			return refuse("The tool grant, package, or Tools settings changed.")
		case errors.Is(err, session.ErrQuestionInvalid):
			return refuse(err.Error())
		case err != nil:
			slog.WarnContext(ctx, "authorize plugin tool", "tool", name, "error", err)
			return refuse("Dex could not confirm Owner approval.")
		}
		if !approved {
			return toolResult(tasktools.PluginResult{Text: "Waiting for Owner approval. After approval, call the tool again with the same arguments."}), nil
		}
	} else if _, err := grant.current(callCtx, s.q, c.BotID, true); err != nil {
		return refuse("Dex could not confirm the tool grant and configuration.")
	}

	vmCtx := callContext(callCtx, grant.plugin, secrets, targets)
	raw, err := s.execute(vmCtx, script, callTool, data, toolTimeout)
	result := failedTool(toolUncertain)
	switch {
	case errors.Is(err, vmbudget.ErrFull):
		result.Text = "All plugin VM slots are busy. " + toolNotRun
	case err != nil || vmCtx.Err() != nil:
		result.Text = "Plugin execution did not complete. " + toolUncertain
	default:
		var effect toolEffect
		if len(raw) > maxToolContent*2 || json.Unmarshal(raw, &effect, json.RejectUnknownMembers(true)) != nil ||
			effect.Content == nil || len(*effect.Content) > maxToolContent {
			result.Text = "The plugin returned an invalid result. " + toolUncertain
		} else {
			info, _ := vmCtx.Value(callContextKey{}).(callInfo)
			result = tasktools.PluginResult{Text: info.redact(*effect.Content), IsError: effect.IsError}
		}
	}
	saveCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer stop()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, err := grant.current(saveCtx, s.q, c.BotID, false); err != nil {
		result = failedTool("The tool grant or Tools settings changed during the call. " + toolUncertain)
	}
	if err := s.receipts.RecordPlugin(saveCtx, c, name, result); err != nil {
		slog.ErrorContext(saveCtx, "record plugin tool", "tool", name, "error", err)
		return toolResult(failedTool("Dex could not save the result. " + toolUncertain)), nil
	}
	return toolResult(result), nil
}

type toolApprover func(context.Context, engine.TaskContext, string, string, func(context.Context, *sqlc.Queries) error) (bool, error)

// ConfigureToolApproval binds the Owner questions used by Tools.
func (s *Service) ConfigureToolApproval(approve toolApprover) {
	s.approveTool = approve
}

func (s *Service) authorizeTool(ctx context.Context, call engine.TaskContext, grant toolGrant, args map[string]any) (bool, error) {
	data, err := json.Marshal(args, json.Deterministic(true))
	if err != nil {
		return false, err
	}
	binding, err := json.Marshal([]any{grant.plugin, grant.tool, grant.digest, grant.generation, grant.token, string(data)})
	if err != nil {
		return false, err
	}
	return s.approveTool(ctx, call, fmt.Sprintf("Run plugin tool %s with arguments %s?", grant.name(), data), strconv.Quote(fmt.Sprintf("%x", sha256.Sum256(binding))),
		func(ctx context.Context, q *sqlc.Queries) error {
			_, err := grant.current(ctx, q, call.BotID, true)
			return err
		})
}
