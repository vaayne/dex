package engine

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/vault"
)

// Extension is the native registration descriptor for tools, prompt sections, and hooks.
type Extension = durable.Extension

// ExtensionRuntime provides bot resources before recovery can execute tools.
type ExtensionRuntime struct {
	RuntimeKey    string
	BotID, BotDir string
	Environment   func(context.Context, int64) (ToolEnvironment, error)
	Secrets       vault.Snapshot
	CLITools      CLITools
}

type ToolEnvironment struct {
	ID      string
	Vars    map[string]string
	Inherit bool
	Handle  runner.Handle
}

// ExtensionSet installs default extensions before the named built-ins to keep
// tool and prompt order stable. Optional extensions are available by name.
// Plugins are the JS plugin extensions of the Bot. An input with ExtensionEdit.Plugins
// selects them. Dex drops a plugin tool whose name another extension uses, because a later
// extension replaces a tool of the same name.
type ExtensionSet struct {
	Before   map[string][]*Extension
	Optional []*Extension
	Plugins  []*Extension
}

// install returns the default extensions and the names of the installed plugin extensions.
func (set ExtensionSet) install(registry harness.Registry, builtins []*Extension) ([]*Extension, []string, error) {
	defaults, err := set.installCore(registry, builtins)
	if err != nil {
		return nil, nil, err
	}
	used := map[string]bool{}
	for _, extension := range slices.Concat(defaults, set.Optional) {
		for _, tool := range extension.Tools {
			used[tool.Name] = true
		}
	}
	var names []string
	for _, plugin := range set.Plugins {
		kept := *plugin
		kept.Tools = nil
		for _, tool := range plugin.Tools {
			if used[tool.Name] {
				slog.Warn("plugin tool not installed: another tool has its name", "extension", plugin.Name, "tool", tool.Name)
				continue
			}
			used[tool.Name] = true
			kept.Tools = append(kept.Tools, tool)
		}
		if len(kept.Tools) == 0 {
			continue
		}
		if err := registry.Install(&kept); err != nil {
			return nil, nil, err
		}
		names = append(names, kept.Name)
	}
	return defaults, names, nil
}

func (set ExtensionSet) installCore(registry harness.Registry, builtins []*Extension) ([]*Extension, error) {
	var defaults []*Extension
	matches := 0
	for _, builtin := range builtins {
		if before, ok := set.Before[builtin.Name]; ok {
			matches++
			defaults = append(defaults, before...)
		}
		defaults = append(defaults, builtin)
	}
	if matches != len(set.Before) {
		return nil, fmt.Errorf("default extension placement refers to an unknown built-in")
	}
	for _, group := range [][]*Extension{defaults, set.Optional} {
		for _, extension := range group {
			for _, tool := range extension.Tools {
				if !slices.Contains(eagerTools, tool.Name) {
					tool.Deferred = true
				}
			}
			if err := registry.Install(extension); err != nil {
				return nil, err
			}
		}
	}
	return defaults, nil
}

// eagerTools are offered up front when the Session installs them. Find other
// built-in tools with tool_search or codemode.
var eagerTools = []string{
	"read", "write", "edit", "bash", "codemode", "tool_search", "skill_read", "notify_user", "ask_user",
	"session_report", "memory_source_read", "automation_report", "event_read", "event_report", "event_review_diff",
}

const TaskDeliveryToolsExtension = "task-delivery-tools"

var deliveryToolNames = []string{"task_read", "task_post", "task_update"}

// TaskDeliveryTools makes the selected Task tools eager for native delivery.
// The base registrations stay deferred in other Sessions.
func TaskDeliveryTools() *Extension {
	ext := &Extension{Name: TaskDeliveryToolsExtension}
	for _, name := range deliveryToolNames {
		ext.Wraps = append(ext.Wraps, durable.ToolWrap{Tool: name, Wrap: func(tool *durable.ToolRegistration) *durable.ToolRegistration {
			eager := *tool
			eager.Deferred = false
			return &eager
		}})
	}
	return ext
}

// Keep automation_report registered while a follow-up enters the queue.
// Hide its declaration based on the input that started the active generation.
func automationReportPrompt(store durable.Storage) *Extension {
	isNonAutomationRun := func(ctx context.Context, api harness.HookAPI, taskID durable.TaskID) (bool, error) {
		live, err := durable.Snapshot(ctx, api, harness.LiveDoc, api.ConversationID())
		if err != nil || live == nil || live.Run == nil || len(live.Run.Inputs) == 0 {
			return false, err
		}
		if taskID != 0 && live.Run.TaskID != taskID {
			return false, nil
		}
		sub, err := store.Submission(ctx, live.Run.Inputs[0])
		if err != nil {
			return false, err
		}
		if sub != nil && sub.Entry != nil {
			entry, err := api.Entry(ctx, *sub.Entry)
			if err != nil || (entry != nil && metadata(entry.Data).Origin == "automation") {
				return false, err
			}
		}
		return true, nil
	}
	return &Extension{Name: "automation-report-prompt", Hooks: []durable.HookRegistration{
		harness.Hook(harness.GenerationTask, &harness.GenerationHooks{
			BeforeRequest: func(ctx context.Context, req harness.GenerationRequest, api harness.HookAPI) (*harness.GenerationRequest, error) {
				hide, err := isNonAutomationRun(ctx, api, api.TaskID())
				if err != nil || !hide {
					return nil, err
				}
				for i, message := range req.Messages {
					system, ok := message.(ai.SystemMessage)
					if !ok {
						continue
					}
					index := slices.IndexFunc(system.ToolsAdded, func(tool ai.ToolSchema) bool { return tool.Name == "automation_report" })
					if index >= 0 {
						system.ToolsAdded = slices.Concat(system.ToolsAdded[:index], system.ToolsAdded[index+1:])
						req.Messages[i] = system
					}
				}
				return &req, nil
			},
		}),
		harness.Hook(harness.ToolTask, &harness.ToolHooks{
			AfterTool: func(ctx context.Context, call harness.ToolHookCall, result durable.ToolExecutionResult, api harness.HookAPI) (*durable.ToolExecutionResult, error) {
				if call.Name != "automation_report" || result.IsError == nil || !*result.IsError {
					return nil, nil
				}
				isUnavailable := slices.ContainsFunc(result.Diagnostics, func(d durable.ToolDiagnostic) bool {
					return d.Code == "tool_unavailable"
				})
				if !isUnavailable {
					return nil, nil
				}
				hide, err := isNonAutomationRun(ctx, api, 0)
				if err != nil || !hide {
					return nil, err
				}
				denied := harness.Error("automation_report", "automation_report is only available during an Automation run")
				return &denied, nil
			},
		}),
	}}
}

// ExtensionEdit selects installed extensions by their persisted names. Plugins adds the
// plugin extensions that the Bot has now.
type ExtensionEdit struct {
	Add, Remove []string
	Plugins     bool
}

const (
	EventToolsExtension         = "event-tools"
	EventReportToolsExtension   = "event-report-tools"
	EventResearchToolsExtension = "event-research-tools"
)

func eventExtension(origin string) string {
	switch {
	case strings.HasPrefix(origin, "event-research"):
		return EventResearchToolsExtension
	case strings.HasPrefix(origin, "event-report"):
		return EventReportToolsExtension
	case strings.HasPrefix(origin, "event"):
		return EventToolsExtension
	default:
		return ""
	}
}

func extensionNames(list []string) []*Extension {
	out := make([]*Extension, 0, len(list))
	for _, name := range list {
		out = append(out, &Extension{Name: name})
	}
	return out
}

func (edit ExtensionEdit) native() *harness.ExtensionEdit {
	return &harness.ExtensionEdit{Add: extensionNames(edit.Add), Remove: extensionNames(edit.Remove)}
}

// Both runtimes select the same Dex extensions from the same Bot snapshot.
func (a *Bots) inputExtensionEdit(input Input, plugins []string) ExtensionEdit {
	var edit ExtensionEdit
	if a.config.InputExtensions != nil {
		edit = a.config.InputExtensions(input)
	}
	if eventExtension(input.Origin) == "" && input.Origin != "dream" &&
		!strings.Contains(input.Source, "/dream/") && edit.Plugins {
		edit.Add = append(edit.Add, plugins...)
	}
	return edit
}

// A Main report may use the business tools whose handlers enforce its input scope.
func eventReportTools() harness.AgentChange {
	extensions := extensionNames([]string{
		"local-compaction", "tool-search", EventReportToolsExtension,
		"sessions", "session-reading", "outbox", "tasks", "automations", "ask-user",
	})
	names := []string{
		"tool_search", "event_read", "session_new", "session_read", "notify_user", "ask_user",
		"task_read", "task_list", "task_new", "automation_list", "automation_get", "automation_run",
	}
	tools := make([]*durable.ToolRegistration, 0, len(names))
	for _, name := range names {
		tools = append(tools, &durable.ToolRegistration{
			Name: name,
		})
	}
	return harness.AgentChange{
		Extensions: harness.SetTo(harness.ExtensionChange{List: extensions}),
		Tools:      harness.SetTo(harness.ToolChange{List: tools}),
	}
}

func storedEventExtension(state *harness.AgentState) string {
	if state == nil || state.Extensions == nil {
		return ""
	}
	for _, role := range []string{EventToolsExtension, EventReportToolsExtension, EventResearchToolsExtension} {
		if slices.Contains(state.Extensions.Names, role) || slices.Contains(state.Extensions.Add, role) {
			return role
		}
	}
	return ""
}

// pluginExtensions returns the plugin extension names of the open Bot. An input after a reload
// gets the new names.
func (a *Bots) pluginExtensions(botID string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if res := a.resources[botID]; res != nil {
		return slices.Clone(res.plugins)
	}
	return nil
}
