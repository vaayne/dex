package pluginhost

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	tasksvc "github.com/recally-io/dex/internal/task"
	tasktools "github.com/recally-io/dex/internal/task/tools"
)

const (
	callTool = `const r = load("request"); const f = globalThis.dexPlugin?.tools?.[r.tool];
if (typeof f !== "function") throw new Error("missing tool"); return await f(r);`
	// A tool call includes its upstream requests.
	toolTimeout    = 30 * time.Second
	maxToolContent = 64 << 10
	maxToolLinks   = 16
	// ToolExtensionPrefix starts the native extension name of each plugin.
	ToolExtensionPrefix = "plugin:"
)

const (
	toolUncertain = "The action may have run. Check the result before you try again."
	toolNotRun    = "Nothing ran."
)

type toolRequest struct {
	Tool         string            `json:"tool"`
	Args         map[string]any    `json:"args"`
	SourceID     string            `json:"sourceId"`
	Config       api.PluginConfig  `json:"config"`
	Secrets      map[string]string `json:"secrets"`
	OperationKey string            `json:"operationKey"`
}

type toolEffect struct {
	Content *string    `json:"content"`
	IsError bool       `json:"isError"`
	Links   []toolLink `json:"links"`
}

type toolLink struct {
	TaskID   string         `json:"taskId"`
	SourceID string         `json:"sourceId"`
	Object   tasksvc.Object `json:"object"`
}

// ConfigureTools binds the Task tool receipts and the reload of Bot tools. changed gets each
// Bot whose plugin tools can be out of date.
func (s *Service) ConfigureTools(receipts *tasktools.Service, changed func(botID string)) {
	s.receipts, s.toolsChanged = receipts, changed
}

// notifyTools asks each Bot that selected the plugin to reload its tools when it is idle.
func (s *Service) notifyTools(ctx context.Context, plugin string) {
	bots, err := s.q.ListPluginBots(ctx, plugin)
	if err != nil {
		slog.ErrorContext(ctx, "list plugin Bots", "plugin", plugin, "error", err)
		return
	}
	s.notifyBots(bots)
}

func (s *Service) notifyBots(bots []string) {
	if s.toolsChanged == nil {
		return
	}
	for _, id := range bots {
		s.toolsChanged(id)
	}
}

// ToolExtensions returns one native extension for each plugin that the Bot selected. A plugin
// that is disabled, has no tools, or has no enabled Source gives no extension.
func (s *Service) ToolExtensions(ctx context.Context, botID string) ([]*engine.Extension, error) {
	if !s.available() || s.receipts == nil {
		return nil, nil
	}
	rows, err := s.q.ListBotToolPlugins(ctx, botID)
	if err != nil {
		return nil, err
	}
	var out []*engine.Extension
	for _, row := range rows {
		m, err := parseManifest([]byte(row.Manifest))
		if err != nil {
			return nil, fmt.Errorf("plugin %s manifest: %w", row.Name, err)
		}
		if len(tools(m)) == 0 {
			continue
		}
		sources, err := s.q.ListPluginSources(ctx, row.Name)
		if err != nil {
			return nil, err
		}
		sources = slices.DeleteFunc(sources, func(source sqlc.PluginSource) bool { return source.Enabled == 0 })
		if len(sources) == 0 {
			continue
		}
		extension := &engine.Extension{Name: ToolExtensionPrefix + row.Name}
		for _, tool := range tools(m) {
			extension.Tools = append(extension.Tools, s.toolRegistration(botID, row.Name, row.Digest, tool, sources))
		}
		out = append(out, extension)
	}
	return out, nil
}

func (s *Service) toolRegistration(botID, plugin, digest string, tool api.PluginTool, sources []sqlc.PluginSource) *durable.ToolRegistration {
	name := plugin + "_" + tool.Name
	ids := make([]any, len(sources))
	names := make([]string, len(sources))
	for i, source := range sources {
		ids[i] = source.ID
		names[i] = fmt.Sprintf("%s (%s)", source.ID, source.Name)
	}
	parameters := maps.Clone(map[string]any(tool.Parameters))
	properties, _ := parameters["properties"].(map[string]any)
	properties = maps.Clone(properties)
	if properties == nil {
		properties = map[string]any{}
	}
	properties["sourceId"] = map[string]any{"type": "string", "enum": ids, "description": "The ID of the " + plugin + " Source to use. Sources: " + strings.Join(names, ", ") + "."}
	parameters["properties"] = properties
	required, _ := parameters["required"].([]any)
	parameters["required"] = append(slices.Clone(required), "sourceId")
	return &durable.ToolRegistration{
		Name: name, Description: tool.Description, Parameters: parameters,
		// The tool can change other systems, so an uncertain call never runs again.
		Replay: durable.ReplayUnsafe,
		// A code mode script cannot call the tool. Each call is one model decision.
		Callers: []durable.ToolCaller{durable.CallerModel},
		Execute: engine.BindTool(botID, func(ctx context.Context, raw any, call engine.ToolCall) (durable.ToolExecutionResult, error) {
			text, isError, err := s.runTool(ctx, call, plugin, digest, tool.Name, raw)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: text}}, IsError: new(isError)}, nil
		}),
	}
}

// runTool checks the call again before it starts a VM. A Go error is only for an interrupted
// call, so that the native runtime settles it as interrupted.
func (s *Service) runTool(ctx context.Context, call engine.ToolCall, plugin, digest, tool string, raw any) (string, bool, error) {
	name := plugin + "_" + tool
	c, err := call.Context(ctx)
	if err != nil {
		return "", false, err
	}
	prior, ok, err := s.receipts.PluginReceipt(ctx, c, name)
	if err != nil {
		return toolRefusal(ctx, err)
	}
	if ok {
		return prior.Text, prior.IsError, nil
	}
	// The digest of the arguments that the gate saw, before Dex removes sourceId.
	argsDigest, digestErr := engine.ArgumentsDigest(raw)
	args, err := durable.FromJsonValue[map[string]any](raw)
	sourceID, _ := args["sourceId"].(string)
	if err != nil || args == nil {
		return "Use an arguments object. " + toolNotRun, true, nil //nolint:nilerr // the model reads bad arguments as a tool error.
	}
	delete(args, "sourceId")

	current, err := s.q.GetPluginToolState(ctx, sqlc.GetPluginToolStateParams{BotID: c.BotID, PluginName: plugin})
	if errors.Is(err, sql.ErrNoRows) {
		return "This Bot did not select the plugin, or the Owner disabled it. " + toolNotRun, true, nil
	}
	if err != nil {
		return toolRefusal(ctx, err)
	}
	if current.Digest != digest {
		return "The plugin changed after this Bot loaded its tools. Dex loads the new tools when the Bot is idle. " + toolNotRun, true, nil
	}
	var state sqlc.GetSourceStateRow
	if _, err := uuid.Parse(sourceID); err == nil {
		state, err = s.q.GetSourceState(ctx, sourceID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return toolRefusal(ctx, err)
		}
	}
	if state.PluginSource.PluginName != plugin || state.Digest != digest || state.PluginGeneration != current.Generation {
		return "Use the ID of an enabled Source of this plugin. " + toolNotRun, true, nil
	}
	refusal, err := s.checkPin(ctx, call, name, digestErr, argsDigest, state)
	if err != nil {
		return toolRefusal(ctx, err)
	}
	if refusal != "" {
		return refusal + " " + toolNotRun, true, nil
	}
	manifest, err := parseManifest([]byte(state.Manifest))
	if err != nil {
		return toolRefusal(ctx, err)
	}
	in, err := s.prepare(ctx, state, manifest)
	if errors.Is(err, errStale) {
		return "The plugin or its Source changed. " + toolNotRun, true, nil
	}
	if err != nil {
		return toolRefusal(ctx, err)
	}
	data, err := json.Marshal(toolRequest{Tool: tool, Args: args, SourceID: sourceID, Config: in.config, Secrets: in.secrets, OperationKey: c.Key})
	if err != nil {
		return toolRefusal(ctx, err)
	}
	var origins []string
	if manifest.Fetch != nil {
		origins = manifest.Fetch.Origins
	}
	result, err := s.execute(callContext(ctx, plugin, in.secrets, origins), in.script, callTool, data, toolTimeout)
	if ctx.Err() != nil || errors.Is(err, errAborted) {
		// The upstream request can be in flight. The native runtime reports the interruption.
		return "", false, cmp.Or(ctx.Err(), err)
	}
	if isBudgetError(err) {
		return "All plugin VM slots are busy. " + toolNotRun + " Try again later.", true, nil
	}
	if err != nil {
		return err.Error() + ". " + toolUncertain, true, nil //nolint:nilerr // the model reads a plugin failure as a tool error.
	}

	var effect toolEffect
	if len(result) > maxToolContent*2 || json.Unmarshal(result, &effect, json.RejectUnknownMembers(true)) != nil || effect.Content == nil ||
		len(*effect.Content) > maxToolContent || len(effect.Links) > maxToolLinks || effect.IsError && len(effect.Links) != 0 {
		return "The plugin returned an invalid result. " + toolUncertain, true, nil //nolint:nilerr // the model reads an invalid result as a tool error.
	}
	content := *effect.Content
	links, err := toolLinks(effect.Links, state.PluginSource, manifest)
	if err != nil {
		return fmt.Sprintf("Dex did not link the result: %v. %s\n\nPlugin result: %s", err, toolUncertain, content), true, nil
	}
	receipt, err := s.receipts.RecordPlugin(ctx, c, name, tasktools.PluginResult{Text: content, IsError: effect.IsError}, links, func(ctx context.Context, q *sqlc.Queries) error {
		now, err := q.GetPluginToolState(ctx, sqlc.GetPluginToolStateParams{BotID: c.BotID, PluginName: plugin})
		if errors.Is(err, sql.ErrNoRows) {
			return errStale
		}
		if err != nil {
			return err
		}
		source, err := q.GetSourceState(ctx, sourceID)
		if errors.Is(err, sql.ErrNoRows) {
			return errStale
		}
		if err != nil {
			return err
		}
		if now.Digest != digest || now.Generation != state.PluginGeneration || source.PluginSource.Generation != state.PluginSource.Generation {
			return errStale
		}
		return nil
	})
	switch {
	case err == nil:
		return receipt.Text, receipt.IsError, nil
	case errors.Is(err, errStale):
		return "The plugin or its Source changed during the call, so Dex did not save the result. " + toolUncertain + "\n\nPlugin result: " + content, true, nil
	case errors.Is(err, tasktools.ErrInvalid), errors.Is(err, tasksvc.ErrForbidden):
		return fmt.Sprintf("Dex did not link the result: %v. %s\n\nPlugin result: %s", err, toolUncertain, content), true, nil
	case ctx.Err() != nil:
		return "", false, ctx.Err()
	default:
		slog.ErrorContext(ctx, "record plugin tool", "plugin", plugin, "error", err)
		return "Dex could not save the result. " + toolUncertain + "\n\nPlugin result: " + content, true, nil
	}
}

// checkPin compares the state that the tool gate allowed the call for with the state that the call
// runs with now. A call that a policy covers runs only for the state that the policies decided.
func (s *Service) checkPin(ctx context.Context, call engine.ToolCall, name string, digestErr error, argsDigest string, state sqlc.GetSourceStateRow) (string, error) {
	pin, ok, err := call.Pinned(ctx)
	if err != nil {
		return "", err
	}
	if !ok {
		covered, err := s.policyCovers(ctx, name)
		if err != nil || !covered {
			return "", err
		}
		return "A tool policy decides this tool now, but it did not decide this call.", nil
	}
	if digestErr != nil {
		return "", digestErr
	}
	want, err := GatePin(argsDigest, ToolBinding{
		Plugin: state.PluginSource.PluginName, Digest: state.Digest, Generation: state.PluginGeneration,
		SourceID: state.PluginSource.ID, SourceGeneration: state.PluginSource.Generation,
	})
	if err != nil {
		return "", err
	}
	if pin != want {
		return "The plugin or its Source changed after the tool policies decided this call.", nil
	}
	return "", nil
}

// toolRefusal tells the model why Dex did not start the plugin.
func toolRefusal(ctx context.Context, err error) (string, bool, error) {
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	if errors.Is(err, tasktools.ErrInvalid) {
		return fmt.Sprintf("Plugin tools need Main or a writable Session: %v. %s", err, toolNotRun), true, nil
	}
	slog.ErrorContext(ctx, "plugin tool", "error", err)
	return "Dex could not check the plugin tool. " + toolNotRun, true, nil
}

// toolLinks accepts only links to declared object types of the Source of the call.
func toolLinks(links []toolLink, source sqlc.PluginSource, manifest api.PluginManifest) ([]tasktools.PluginLink, error) {
	wildcard := slices.Equal(manifest.Trigger.Objects, []string{"*"})
	out := make([]tasktools.PluginLink, len(links))
	for i, l := range links {
		if l.SourceID != source.ID {
			return nil, errors.New("a link must use the Source of the call")
		}
		if !validKey(l.Object.Type) || !validKey(l.Object.Key) || !wildcard && !slices.Contains(manifest.Trigger.Objects, l.Object.Type) {
			return nil, errors.New("a link must name a declared object type and a key")
		}
		if l.TaskID == "" {
			return nil, errors.New("a link must name a Task")
		}
		out[i] = tasktools.PluginLink{TaskID: l.TaskID, Link: tasksvc.Link{
			Namespace: source.PluginName + "/" + source.ID, Object: l.Object, Name: l.Object.Type + " " + l.Object.Key,
		}}
	}
	return out, nil
}

func (s *Service) ListBotPlugins(ctx context.Context, req api.ListBotPluginsRequestObject) (api.ListBotPluginsResponseObject, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list, err := s.botPlugins(ctx, req.BotId)
	return api.ListBotPlugins200JSONResponse(list), err
}

func (s *Service) SetBotPlugins(ctx context.Context, req api.SetBotPluginsRequestObject) (api.SetBotPluginsResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil || req.Body.Plugins == nil || !validSet(req.Body.Plugins, pluginName.MatchString) {
		return nil, invalid("list distinct plugin names")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := q.ClearBotPlugins(ctx, req.BotId); err != nil {
		return nil, err
	}
	for _, name := range req.Body.Plugins {
		row, err := q.GetInstalledPlugin(ctx, name)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, invalid("plugin " + name + " is not installed")
		}
		if err != nil {
			return nil, err
		}
		m, err := parseManifest([]byte(row.Manifest))
		if err != nil {
			return nil, err
		}
		if row.Enabled == 0 || len(tools(m)) == 0 {
			return nil, invalid("plugin " + name + " must be enabled and have tools")
		}
		if err := q.AddBotPlugin(ctx, sqlc.AddBotPluginParams{BotID: req.BotId, PluginName: name}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.notifyBots([]string{req.BotId})
	list, err := s.botPlugins(ctx, req.BotId)
	return api.SetBotPlugins200JSONResponse(list), err
}

// botPlugins lists the installed plugins with tools and marks the ones that the Bot selected.
func (s *Service) botPlugins(ctx context.Context, botID string) (api.BotPluginList, error) {
	out := api.BotPluginList{Plugins: []api.BotPlugin{}}
	if s == nil {
		return out, nil
	}
	selected, err := s.q.ListBotPlugins(ctx, botID)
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
		if len(tools(m)) == 0 {
			continue
		}
		names := make([]string, 0, len(tools(m)))
		for _, tool := range tools(m) {
			names = append(names, m.Name+"_"+tool.Name)
		}
		out.Plugins = append(out.Plugins, api.BotPlugin{Name: row.Name, Version: m.Version, Enabled: row.Enabled != 0, Selected: slices.Contains(selected, row.Name), Tools: names})
	}
	return out, nil
}
