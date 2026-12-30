package harness

import (
	"context"
	"slices"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

type HookAPI interface {
	durable.DocumentReader
	ConversationID() durable.ConversationID
	TaskID() durable.TaskID
	durable.MediaAPI
	Entry(context.Context, durable.EntryID) (*durable.EntryRecord, error)
}

type hookAPI struct {
	*harness
	task durable.RawTask
}

func (a hookAPI) ConversationID() durable.ConversationID { return a.task.ConversationID }
func (a hookAPI) TaskID() durable.TaskID                 { return a.task.ID }
func (a hookAPI) Entry(ctx context.Context, id durable.EntryID) (*durable.EntryRecord, error) {
	entry, err := a.store.VisibleEntry(ctx, a.task.ConversationID, id)
	if err != nil || entry == nil {
		return nil, err
	}
	return &entry.Entry, nil
}

func Hook(task durable.AnyTask, handlers any) durable.HookRegistration {
	return durable.HookRegistration{Task: task.Kind(), Handlers: handlers}
}

var (
	GenerationTask durable.AnyTask = generationTask{}
	ToolTask       durable.AnyTask = toolTask{}
	CompactionTask durable.AnyTask = compactionTask{}
)

type GenerationRequest struct {
	Messages []ai.Message
}
type GenerationHooks struct {
	BeforeRequest func(context.Context, GenerationRequest, HookAPI) (*GenerationRequest, error)
}

type ToolHookCall struct {
	ai.ToolCall
	Parent *ToolHookParent
}
type ToolHookParent struct {
	TaskID durable.TaskID
	CallID string
}
type BeforeToolResult struct {
	Arguments durable.JSONObject
	Block     *string
}
type ToolHooks struct {
	BeforeTool func(context.Context, ToolHookCall, HookAPI) (*BeforeToolResult, error)
	AfterTool  func(context.Context, ToolHookCall, durable.ToolExecutionResult, HookAPI) (*durable.ToolExecutionResult, error)
}
type CompactionDecisionKind string

const CompactionSummary CompactionDecisionKind = "summary"

type CompactionDecision struct {
	Kind    CompactionDecisionKind
	Summary string
}
type CompactionRequest struct {
	Entries      []durable.EntryRecord
	FirstKept    durable.EntryID
	Instructions *string
}
type CompactionHooks struct {
	BeforeCompact func(context.Context, CompactionRequest, HookAPI) (*CompactionDecision, error)
}

func hooksFor[T any](agent durable.Agent, kind string) []T {
	var hooks []T
	for _, extension := range agent.Extensions {
		for _, hook := range extension.Hooks {
			if handlers, ok := hook.Handlers.(T); ok && hook.Task == kind {
				hooks = append(hooks, handlers)
			}
		}
	}
	return hooks
}

func (h *harness) agent(ctx context.Context, id durable.ConversationID) (durable.Agent, durable.RegistrySnapshot, error) {
	registry := h.options.Registry.Snapshot()
	state, err := durable.Snapshot(ctx, h, AgentDoc, id)
	if err != nil {
		return durable.Agent{}, registry, err
	}
	if state == nil {
		state = &AgentState{}
	}
	agent := resolveAgent(*state, registry, h.settings().Extensions)
	unavailable := func(tool *durable.ToolRegistration) bool { return tool.Available != nil && !tool.Available(ctx) }
	agent.Tools = slices.DeleteFunc(agent.Tools, unavailable)
	agent.Callable = slices.DeleteFunc(agent.Callable, unavailable)
	agent.Deferred = slices.DeleteFunc(agent.Deferred, unavailable)
	return agent, registry, nil
}
