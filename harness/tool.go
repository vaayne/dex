package harness

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/delta"
	"github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/harness/schema"
)

type toolTask struct{}

func (toolTask) Kind() string { return "pi.tool" }
func (toolTask) Version() int { return 5 }
func (toolTask) Initial(durable.JSONValue) (durable.JSONValue, error) {
	return durable.JSONObject{"phase": "call"}, nil
}

type toolInput struct {
	Kind         string          `json:"kind"`
	Assistant    durable.EntryID `json:"assistant,omitzero"`
	CallID       string          `json:"callId,omitempty"`
	Unoffered    bool            `json:"unoffered,omitzero"`
	Parent       durable.TaskID  `json:"parent,omitzero"`
	ParentCallID string          `json:"parentCallId,omitempty"`
	Key          string          `json:"key,omitempty"`
	Call         *ai.ToolCall    `json:"call,omitempty"`
	Progress     *bool           `json:"progress,omitempty"`
	Namespace    string          `json:"namespace,omitempty"`
}

// ModelToolAssistant returns the assistant entry that issued the given model tool call.
func ModelToolAssistant(task durable.RawTask, callID string) (durable.EntryID, error) {
	if task.Kind != ToolTask.Kind() {
		return 0, nil
	}
	input, err := durable.FromJSONValue[toolInput](task.Input)
	if err != nil || input.Kind != "model" || input.CallID != callID {
		return 0, err
	}
	return input.Assistant, nil
}

// ModelToolAssistantTx resolves the model assistant entry for a direct or nested (e.g. codemode) tool call.
func ModelToolAssistantTx(tx durable.Tx, task durable.RawTask, callID string) (durable.EntryID, error) {
	cur, curCallID := task, callID
	for range 8 {
		if cur.Kind != ToolTask.Kind() {
			return 0, nil
		}
		input, err := durable.FromJSONValue[toolInput](cur.Input)
		if err != nil {
			return 0, err
		}
		if input.Kind == "model" {
			if input.CallID != curCallID {
				return 0, nil
			}
			return input.Assistant, nil
		}
		if input.Parent == 0 || input.ParentCallID == "" {
			return 0, nil
		}
		if input.Call != nil && input.Call.ID != "" && input.Call.ID != curCallID {
			return 0, nil
		}
		parent, err := tx.Task(input.Parent)
		if err != nil {
			return 0, err
		}
		if parent == nil || parent.ConversationID != task.ConversationID || parent.AbortRequested {
			return 0, nil
		}
		cur, curCallID = *parent, input.ParentCallID
	}
	return 0, nil
}

type toolCheckpoint struct {
	Phase         string              `json:"phase"`
	Arguments     durable.JSONObject  `json:"arguments,omitempty"`
	Replay        durable.ToolReplay  `json:"replay,omitempty"`
	Wake          *durable.WakeReason `json:"wake,omitempty"`
	Checkpoint    durable.JSONValue   `json:"checkpoint,omitempty"`
	HasCheckpoint bool                `json:"-"`
	Tool          string              `json:"tool,omitempty"`
}

func readToolCheckpoint(raw *durable.JSONValue) (toolCheckpoint, error) {
	cp := toolCheckpoint{Phase: "call"}
	if raw == nil {
		return cp, nil
	}
	cp, err := durable.FromJSONValue[toolCheckpoint](*raw)
	if err != nil {
		return cp, err
	}
	if obj, ok := (*raw).(durable.JSONObject); ok {
		if val, exists := obj["checkpoint"]; exists {
			cp.Checkpoint = val
			cp.HasCheckpoint = true
		}
	}
	return cp, nil
}

func (cp toolCheckpoint) toJSONObject() durable.JSONObject {
	obj := durable.JSONObject{"phase": cp.Phase}
	if cp.Arguments != nil {
		obj["arguments"] = cp.Arguments
	}
	if cp.Replay != "" {
		obj["replay"] = cp.Replay
	}
	if cp.Wake != nil {
		obj["wake"] = cp.Wake
	}
	if cp.HasCheckpoint {
		obj["checkpoint"] = cp.Checkpoint
	}
	if cp.Tool != "" {
		obj["tool"] = cp.Tool
	}
	return obj
}

func createToolTask(tx durable.Tx, conversation durable.ConversationID, parent durable.TaskID, input toolInput) (durable.TaskID, error) {
	value, err := durable.ToJSONObject(input)
	if err != nil {
		return 0, err
	}
	return tx.CreateTask(ToolTask, value, durable.TaskOptions{
		Ownership: durable.TaskOwnership{Kind: durable.TaskOwnedByTask, TaskID: parent}, ConversationID: &conversation,
	})
}

func (h *harness) readCall(ctx context.Context, task durable.RawTask) (toolInput, ToolHookCall, error) {
	input, err := durable.FromJSONValue[toolInput](task.Input)
	if err != nil {
		return input, ToolHookCall{}, err
	}
	if input.Kind == "nested" && input.Call != nil {
		return input, ToolHookCall{ToolCall: *input.Call, Parent: &ToolHookParent{TaskID: input.Parent, CallID: input.ParentCallID}}, nil
	}
	entry, err := (hookAPI{h, task}).Entry(ctx, input.Assistant)
	if err != nil {
		return input, ToolHookCall{}, err
	}
	if entry != nil {
		for _, message := range entry.Model {
			if assistant, ok := message.(ai.AssistantMessage); ok {
				for _, content := range assistant.Content {
					if call, ok := content.(ai.ToolCall); ok && call.ID == input.CallID {
						return input, ToolHookCall{ToolCall: call}, nil
					}
				}
			}
		}
	}
	return input, ToolHookCall{}, fmt.Errorf("tool call %q is missing in entry %d", input.CallID, input.Assistant)
}

func resolveToolFromAgent(agent durable.Agent, registry durable.RegistrySnapshot, input toolInput, name string) *durable.ToolRegistration {
	candidates := agent.Tools
	if input.Kind == "nested" {
		candidates = agent.Callable
	}
	for _, candidate := range candidates {
		if candidate.Name == name && (input.Namespace == "" || toolInNamespace(registry, candidate, input.Namespace)) {
			return candidate
		}
	}
	return nil
}

func (h *harness) readSlotProgress(ctx context.Context, conversationID durable.ConversationID, taskID durable.TaskID) (durable.JSONValue, bool, []durable.ToolDiagnostic) {
	live, err := durable.Snapshot(ctx, h, LiveDoc, conversationID)
	if err != nil || live == nil {
		return nil, false, nil
	}
	for _, slot := range live.Tools {
		if slot.TaskID != nil && *slot.TaskID == taskID {
			return slot.Details, slot.Details != nil, slices.Clone(slot.Diagnostics)
		}
	}
	for _, slot := range live.NestedTools {
		if slot.TaskID == taskID {
			return slot.Details, slot.Details != nil, slices.Clone(slot.Diagnostics)
		}
	}
	return nil, false, nil
}

func (h *harness) runTool(ctx context.Context, task durable.RawTask, resumed bool) error {
	input, call, err := h.readCall(ctx, task)
	if err != nil {
		return err
	}
	agent, registry, err := h.toolAgent(ctx, task, input, call.Name)
	if err != nil {
		return err
	}
	hooks := hooksFor[*ToolHooks](agent, task.Kind)
	endWithStatus := func(result durable.ToolExecutionResult, status durable.TaskOutcomeStatus) error {
		api := hookAPI{h, task}
		for _, hook := range hooks {
			if hook.AfterTool != nil {
				updated, err := hook.AfterTool(ctx, call, result, api)
				if err != nil {
					result = Error("after_tool", err.Error())
					break
				}
				if updated != nil {
					result = *updated
				}
			}
		}
		return h.finishTool(ctx, task, input, call.ToolCall, result, status)
	}
	end := func(result durable.ToolExecutionResult) error {
		return endWithStatus(result, durable.OutcomeCompleted)
	}
	checkpoint, err := readToolCheckpoint(task.State.Checkpoint)
	if err != nil {
		return err
	}
	name := call.Name
	if checkpoint.Tool != "" {
		name = checkpoint.Tool
	}

	var args durable.JSONObject
	var wake *durable.WakeReason
	var parkedCP durable.JSONValue
	var hasParkedCP bool
	var tool *durable.ToolRegistration

	switch checkpoint.Phase {
	case "parked":
		wake = task.State.Wake
		parkedCP = checkpoint.Checkpoint
		hasParkedCP = checkpoint.HasCheckpoint
		args = checkpoint.Arguments
		if args == nil {
			args = durable.JSONObject{}
		}
		tool = resolveToolFromAgent(agent, registry, input, name)
		if tool == nil {
			msg := fmt.Sprintf("Tool %s is not available", name)
			if h.options.OnReport != nil {
				h.options.OnReport(durable.Report{Kind: "tool", Error: fmt.Errorf("%s: its parked call %s cannot run again", msg, call.ID)})
			}
			details, hasDetails, diags := h.readSlotProgress(ctx, task.ConversationID, task.ID)
			errRes := Error("tool_unavailable", msg)
			errRes.Diagnostics = append(diags, errRes.Diagnostics...)
			if hasDetails {
				errRes.Details = details
				errRes.HasDetails = true
			}
			return endWithStatus(errRes, durable.OutcomeFailed)
		}
	case "execute":
		args = checkpoint.Arguments
		if args == nil {
			args = durable.JSONObject{}
		}
		wake = checkpoint.Wake
		parkedCP = checkpoint.Checkpoint
		hasParkedCP = checkpoint.HasCheckpoint
		tool = resolveToolFromAgent(agent, registry, input, name)
		if resumed && (checkpoint.Replay != durable.ReplaySafe || tool == nil || tool.Replay != durable.ReplaySafe) {
			if wake != nil && tool != nil && tool.Cancel != nil {
				h.cancelTool(ctx, task, input, call, agent, registry, tool, args, parkedCP, hasParkedCP)
			}
			details, hasDetails, diags := h.readSlotProgress(ctx, task.ConversationID, task.ID)
			errRes := Error("interrupted", fmt.Sprintf("Tool %s was interrupted and may have partially run", name))
			if retained := h.readSlotOutput(ctx, task.ConversationID, task.ID); retained != "" {
				errRes.Output = []ai.ToolResultMessageContent{ai.TextContent{Text: retained}}
			}
			errRes.Diagnostics = append(diags, errRes.Diagnostics...)
			if hasDetails {
				errRes.Details = details
				errRes.HasDetails = true
			}
			return endWithStatus(errRes, durable.OutcomeFailed)
		}
		if tool == nil {
			return end(Error("tool_unavailable", fmt.Sprintf("Tool %s is not available", name)))
		}
	case "call":
		if input.Unoffered {
			return end(Error("tool_unavailable", fmt.Sprintf("Tool %s is not available", call.Name)))
		}
		tool = resolveToolFromAgent(agent, registry, input, name)
		if tool == nil {
			return end(Error("tool_unavailable", fmt.Sprintf("Tool %s is not available", name)))
		}
		args = call.Arguments
		if args == nil {
			args = durable.JSONObject{}
		}
		if call.ArgumentsError != "" {
			return end(Error("invalid_arguments", call.ArgumentsError))
		}
		if tool.PrepareArguments != nil {
			repaired, err := tool.PrepareArguments(args)
			if err != nil {
				return end(Error("invalid_arguments", err.Error()))
			}
			args, err = durable.ToJSONObject(repaired)
			if err != nil {
				return end(Error("invalid_arguments", err.Error()))
			}
		}
		call.Arguments = args
		for _, hook := range hooks {
			if hook.BeforeTool == nil {
				continue
			}
			updated, err := hook.BeforeTool(ctx, call, hookAPI{h, task})
			if err != nil {
				return end(Error("blocked", err.Error()))
			}
			if updated != nil {
				if updated.Block != nil {
					return end(Error("blocked", *updated.Block))
				}
				if updated.Arguments != nil {
					args = updated.Arguments
					call.Arguments = args
				}
			}
		}
	default:
		return endWithStatus(Error("interrupted", "Tool execution was interrupted and its result is unknown."), durable.OutcomeFailed)
	}

	call.Arguments = args
	validator, err := schema.Compile(tool.Parameters)
	if err != nil {
		return end(Error("invalid_arguments", err.Error()))
	}
	if err := validator.Validate(args); err != nil {
		return end(Error("invalid_arguments", err.Error()))
	}
	var executionEnv env.ExecutionEnv
	if h.options.Env != nil {
		executionEnv, err = h.options.Env(ctx, EnvTarget{ConversationID: task.ConversationID, Cwd: agent.Cwd, Read: h})
		if err != nil {
			return end(Error("environment", err.Error()))
		}
	}
	replay := durable.ReplayUnsafe
	if tool.Replay == durable.ReplaySafe {
		replay = durable.ReplaySafe
	}
	intent := toolCheckpoint{
		Phase:         "execute",
		Arguments:     args,
		Replay:        replay,
		Wake:          wake,
		Checkpoint:    parkedCP,
		HasCheckpoint: hasParkedCP,
		Tool:          name,
	}
	if err := h.recordToolIntent(ctx, task, intent, wake != nil); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var initDetails durable.JSONValue
	var hasInitDetails bool
	var initDiags []durable.ToolDiagnostic
	streams := input.Kind == "model" || input.Progress == nil || *input.Progress
	if wake != nil && streams {
		initDetails, hasInitDetails, initDiags = h.readSlotProgress(ctx, task.ConversationID, task.ID)
	}
	api := newToolAPI(h, task, call.ID, registry, executionEnv, tool, wake, parkedCP, hasParkedCP, initDetails, hasInitDetails, initDiags, false, streams)
	result, err := tool.Execute(ctx, args, api)
	api.stopOutputFlush()
	if ctx.Err() != nil {
		if text, _ := api.RetainedOutput(); text != "" {
			h.saveAbortedOutput(task.ID, text)
		}
		return ctx.Err()
	}
	outcomeStatus := durable.OutcomeCompleted
	if err != nil {
		result = Error("execution_error", err.Error())
		outcomeStatus = durable.OutcomeFailed
	} else if result.Park != nil {
		invalidReason, parkErr := h.parkTool(ctx, task, input, call, agent, registry, tool, args, replay, result, api)
		if parkErr != nil {
			return parkErr
		}
		if invalidReason == "" {
			return nil
		}
		result = Error("invalid_park", fmt.Sprintf("Tool %s returned an invalid park: %s", call.Name, invalidReason))
		outcomeStatus = durable.OutcomeFailed
	}
	if result.HasStructuredOutput && tool.StructuredOutputSchema != nil {
		validator, err := schema.Compile(tool.StructuredOutputSchema)
		if err != nil {
			result = Error("invalid_result", err.Error())
		} else if valid, err := validator.Check(result.StructuredOutput); err != nil || !valid {
			result = Error("invalid_result", "The tool result does not match its schema.")
		}
	}
	if !result.HasDetails && api.hasDetails {
		result.Details = api.details
		result.HasDetails = true
	}
	result.Diagnostics = append(api.diagnostics, result.Diagnostics...)
	return endWithStatus(result, outcomeStatus)
}

var errParkAborted = errors.New("tool park aborted")

func (h *harness) parkTool(
	ctx context.Context,
	task durable.RawTask,
	input toolInput,
	call ToolHookCall,
	agent durable.Agent,
	registry durable.RegistrySnapshot,
	tool *durable.ToolRegistration,
	args durable.JSONObject,
	replay durable.ToolReplay,
	result durable.ToolExecutionResult,
	api *toolAPI,
) (string, error) {
	if reason := parkError(tool, result, api); reason != "" {
		return reason, nil
	}
	park := result.Park
	if park.Kind == durable.ToolParkWait {
		if len(park.On) == 0 {
			return "wait requires at least one task", nil
		}
		switch park.Policy {
		case durable.JoinAny, durable.JoinAllSettled, durable.JoinFailFast:
		default:
			return fmt.Sprintf("invalid wait policy %q", park.Policy), nil
		}
		for _, id := range park.On {
			child, err := h.GetTask(ctx, id)
			if err != nil {
				return "", err
			}
			if child == nil || child.Owner == nil || *child.Owner != task.ID {
				return fmt.Sprintf("task %d is not owned by the call", id), nil
			}
		}
	}
	parked := toolCheckpoint{
		Phase:         "parked",
		Arguments:     args,
		Replay:        replay,
		Checkpoint:    park.Checkpoint,
		HasCheckpoint: park.HasCheckpoint,
		Tool:          tool.Name,
	}
	streams := input.Kind == "model" || input.Progress == nil || *input.Progress
	_, err := h.commit(ctx, func(tx durable.Tx) (any, error) {
		current, err := tx.Task(task.ID)
		if err != nil || current == nil {
			return nil, err
		}
		if current.AbortRequested {
			return nil, errParkAborted
		}
		cpVal, err := durable.ToJSONValue(parked.toJSONObject())
		if err != nil {
			return nil, err
		}
		nextState := durable.TaskState[durable.JSONValue, durable.JSONValue]{
			Checkpoint: &cpVal,
		}
		var slotStatus ToolSlotStatus
		if park.Kind == durable.ToolParkSleep {
			nextState.Status = durable.TaskSleeping
			nextState.Until = park.Until
			nextState.Signals = slices.Clone(park.Signals)
			if err := durable.CheckSleep(nextState, current.Memos, current.ID); err != nil {
				return nil, err
			}
			slotStatus = ToolSlotSleeping
		} else {
			nextState.Status = durable.TaskWaiting
			nextState.On = slices.Clone(park.On)
			nextState.Policy = park.Policy
			slotStatus = ToolSlotWaiting
		}
		live, err := durable.TxDoc(tx, LiveDoc, task.ConversationID)
		if err != nil {
			return nil, err
		}
		if err := updateSlotForPark(live, task.ID, slotStatus, streams, api.details, api.hasDetails, api.diagnostics); err != nil {
			return nil, err
		}
		current.State = nextState
		return nil, tx.SaveTask(*current)
	})
	if err == nil {
		return "", nil
	}
	if errors.Is(err, errParkAborted) || ctx.Err() != nil || h.ctx.Err() != nil {
		cleanupCtx := context.WithoutCancel(ctx)
		if current, readErr := h.GetTask(cleanupCtx, task.ID); readErr == nil && current != nil && current.AbortRequested {
			h.cancelTool(cleanupCtx, task, input, call, agent, registry, tool, args, park.Checkpoint, park.HasCheckpoint)
		}
		if errors.Is(err, errParkAborted) {
			return "", context.Canceled
		}
		return "", err
	}
	return err.Error(), nil
}

func (h *harness) cancelTool(
	ctx context.Context,
	task durable.RawTask,
	_ toolInput,
	call ToolHookCall,
	agent durable.Agent,
	registry durable.RegistrySnapshot,
	tool *durable.ToolRegistration,
	args durable.JSONObject,
	checkpoint durable.JSONValue,
	hasCheckpoint bool,
) {
	if tool == nil || tool.Cancel == nil {
		return
	}
	var executionEnv env.ExecutionEnv
	if h.options.Env != nil {
		var err error
		executionEnv, err = h.options.Env(ctx, EnvTarget{ConversationID: task.ConversationID, Cwd: agent.Cwd, Read: h})
		if err != nil {
			if h.options.OnReport != nil {
				h.options.OnReport(durable.Report{Kind: "extension", Error: err})
			}
			return
		}
	}
	api := newToolAPI(h, task, call.ID, registry, executionEnv, tool, nil, checkpoint, hasCheckpoint, nil, false, nil, true, false)
	if err := tool.Cancel(ctx, args, api); err != nil && ctx.Err() == nil && h.options.OnReport != nil {
		h.options.OnReport(durable.Report{Kind: "extension", Error: err})
	}
}

func toolInNamespace(_ durable.RegistrySnapshot, tool *durable.ToolRegistration, name string) bool {
	return tool.Namespace != nil && tool.Namespace.Name == name
}

// HarnessError returns the tool error result for a harness diagnostic.
func Error(code, message string) durable.ToolExecutionResult {
	return durable.ToolExecutionResult{IsError: new(true), Diagnostics: []durable.ToolDiagnostic{{Severity: durable.DiagnosticError, Code: code, Message: message}}}
}

func (h *harness) recordToolIntent(ctx context.Context, task durable.RawTask, checkpoint toolCheckpoint, keepProgress bool) error {
	_, err := h.commit(ctx, func(tx durable.Tx) (any, error) {
		current, err := tx.Task(task.ID)
		if err != nil {
			return nil, err
		}
		if current.AbortRequested {
			return nil, context.Canceled
		}
		live, err := durable.TxDoc(tx, LiveDoc, task.ConversationID)
		if err != nil {
			return nil, err
		}
		if err := updateSlotForRun(live, task.ID, keepProgress); err != nil {
			return nil, err
		}
		return nil, saveCheckpoint(tx, current, checkpoint.toJSONObject())
	})
	return err
}

func (h *harness) abortTool(task durable.RawTask) error {
	input, call, err := h.readCall(h.ctx, task)
	if err != nil {
		return err
	}
	checkpoint, err := readToolCheckpoint(task.State.Checkpoint)
	if err != nil {
		return err
	}
	name := call.Name
	if checkpoint.Tool != "" {
		name = checkpoint.Tool
	}
	if checkpoint.Phase == "parked" || (checkpoint.Phase == "execute" && checkpoint.Wake != nil) {
		agent, registry, agentErr := h.agent(h.ctx, task.ConversationID)
		var tool *durable.ToolRegistration
		if agentErr == nil && !input.Unoffered {
			tool = resolveToolFromAgent(agent, registry, input, name)
		}
		if tool != nil {
			h.cancelTool(h.ctx, task, input, call, agent, registry, tool, checkpoint.Arguments, checkpoint.Checkpoint, checkpoint.HasCheckpoint)
		} else if h.options.OnReport != nil {
			h.options.OnReport(durable.Report{
				Kind:  "tool",
				Error: fmt.Errorf("tool %s is not available: its parked call %s was not cancelled", name, call.ID),
			})
		}
	}
	var errRes durable.ToolExecutionResult
	if input.Unoffered {
		errRes = Error("tool_unavailable", fmt.Sprintf("Tool %s is not available", call.Name))
	} else {
		errRes = Error("aborted", fmt.Sprintf("Tool %s was aborted", call.Name))
		retained := h.takeAbortedOutput(task.ID)
		if retained == "" {
			retained = h.readSlotOutput(h.ctx, task.ConversationID, task.ID)
		}
		if retained != "" {
			errRes.Output = []ai.ToolResultMessageContent{ai.TextContent{Text: retained}}
		}
	}
	return h.finishTool(h.ctx, task, input, call.ToolCall, errRes, durable.OutcomeAborted)
}

func (h *harness) readSlotOutput(ctx context.Context, conversation durable.ConversationID, id durable.TaskID) string {
	live, err := durable.Snapshot(ctx, h, LiveDoc, conversation)
	if err != nil || live == nil {
		return ""
	}
	for _, slot := range live.Tools {
		if slot.TaskID != nil && *slot.TaskID == id && slot.Output != nil {
			return *slot.Output
		}
	}
	for _, slot := range live.NestedTools {
		if slot.TaskID == id && slot.Output != nil {
			return *slot.Output
		}
	}
	return ""
}

func updateSlotForRun(live *delta.Object, id durable.TaskID, keepProgress bool) error {
	for _, key := range []string{"tools", "nestedTools"} {
		slots := live.Array(key)
		for index := range slots.Len() {
			slot := slots.Object(index)
			if slot.Get("taskId") != float64(id) {
				continue
			}
			if err := slot.Set("status", string(ToolSlotRunning)); err != nil {
				return err
			}
			for _, field := range []string{"output", "droppedBytes", "droppedLines"} {
				if err := slot.Delete(field); err != nil {
					return err
				}
			}
			if !keepProgress {
				_ = slot.Delete("details")
				_ = slot.Delete("diagnostics")
			}
			return nil
		}
	}
	return nil
}

func updateSlotForPark(live *delta.Object, id durable.TaskID, status ToolSlotStatus, streams bool, details durable.JSONValue, hasDetails bool, diagnostics []durable.ToolDiagnostic) error {
	for _, key := range []string{"tools", "nestedTools"} {
		slots := live.Array(key)
		for index := range slots.Len() {
			slot := slots.Object(index)
			if slot.Get("taskId") != float64(id) {
				continue
			}
			if streams && hasDetails {
				if err := setObject(slot, "details", details); err != nil {
					return err
				}
			}
			if streams && len(diagnostics) > 0 {
				if err := setObject(slot, "diagnostics", diagnostics); err != nil {
					return err
				}
			}
			for _, field := range []string{"output", "droppedBytes", "droppedLines"} {
				if err := slot.Delete(field); err != nil {
					return err
				}
			}
			return slot.Set("status", string(status))
		}
	}
	return nil
}

func updateSlot(live *delta.Object, id durable.TaskID, status ToolSlotStatus, entry *durable.EntryID) error {
	for _, key := range []string{"tools", "nestedTools"} {
		slots := live.Array(key)
		for index := range slots.Len() {
			slot := slots.Object(index)
			if slot.Get("taskId") != float64(id) {
				continue
			}
			if err := slot.Set("status", string(status)); err != nil {
				return err
			}
			if entry != nil {
				return slot.Set("entry", int64(*entry))
			}
			return nil
		}
	}
	return nil
}

func (h *harness) finishTool(ctx context.Context, task durable.RawTask, input toolInput, call ai.ToolCall, result durable.ToolExecutionResult, status durable.TaskOutcomeStatus) error {
	_, err := h.commit(ctx, func(tx durable.Tx) (any, error) {
		current, err := tx.Task(task.ID)
		if err != nil || current == nil || current.State.Status == durable.TaskTerminal {
			return nil, err
		}
		if current.AbortRequested && status != durable.OutcomeAborted {
			return nil, context.Canceled
		}
		live, err := durable.TxDoc(tx, LiveDoc, task.ConversationID)
		if err != nil {
			return nil, err
		}
		isError := result.IsError != nil && *result.IsError
		var duration *int64
		if current.StartedAt != nil {
			duration = new(int64(h.now() - *current.StartedAt))
		}
		if result.Usage != nil {
			if err := RecordUsage(tx, task.ConversationID, UsageTools, call.Name, *result.Usage); err != nil {
				return nil, err
			}
		}
		outcome := durable.JSONObject{"kind": "nested"}
		var entryID *durable.EntryID
		if input.Kind == "nested" {
			doc, err := nestedDocument(tx, input.Parent, input.Key)
			if err != nil {
				return nil, err
			}
			if doc.Get("taskId") != float64(task.ID) {
				return nil, fmt.Errorf("nested call %q does not own its receipt", call.ID)
			}
			wire := durable.JSONObject{"taskId": task.ID, "isError": isError, "diagnostics": result.Diagnostics}
			if result.HasStructuredOutput {
				wire["structuredOutput"], wire["structured"] = result.StructuredOutput, true
			} else if status == durable.OutcomeCompleted && !isError {
				wire["structuredOutput"] = nestedOutput(result.Output)
			}
			if result.HasDetails {
				wire["details"] = result.Details
			}
			if result.Usage != nil {
				wire["usage"] = result.Usage
			}
			if duration != nil {
				wire["durationMs"] = *duration
			}
			if err := setObject(doc, "result", wire); err != nil {
				return nil, err
			}
		} else {
			content := slices.Clone(result.Output)
			if len(result.Diagnostics) > 0 {
				var text strings.Builder
				text.WriteString("<harness>\n")
				for _, diagnostic := range result.Diagnostics {
					fmt.Fprintf(&text, "[%s] %s\n", diagnostic.Severity, diagnostic.Message)
				}
				text.WriteString("</harness>")
				content = append(content, ai.TextContent{Text: text.String()})
			}
			message := ai.ToolResultMessage{ToolCallID: call.ID, ToolName: call.Name, Content: content, Details: result.Details,
				Usage: result.Usage, IsError: isError, Timestamp: int64(h.now()), DurationMs: duration}
			entry, err := tx.AppendEntry(task.ConversationID, durable.EntryDraft{Kind: durable.ToolResultEntry.Kind,
				Model: []ai.Message{message}, Data: durable.JSONObject{"diagnostics": result.Diagnostics}, ByTaskID: &task.ID})
			if err != nil {
				return nil, err
			}
			entryID = &entry.ID
			outcome = durable.JSONObject{"kind": "model", "entryId": entry.ID}
			if status == durable.OutcomeCompleted && result.Control != nil {
				outcome["control"] = result.Control
			}
		}
		if err := updateSlot(live, task.ID, ToolSlotDone, entryID); err != nil {
			return nil, err
		}
		return nil, finishTask(tx, current, durable.TaskOutcome[durable.JSONValue]{Status: status, Result: new(durable.JSONValue(outcome))})
	})
	return err
}

func nestedOutput(content []ai.ToolResultMessageContent) any {
	if len(content) == 0 {
		return ""
	}
	if len(content) == 1 {
		if text, ok := content[0].(ai.TextContent); ok {
			return text.Text
		}
		return content[0]
	}
	return content
}

// A pending namespace is a discovery hint. Resolve again against the current agent before dispatch.
func (h *harness) toolAgent(ctx context.Context, t durable.RawTask, input toolInput, name string) (durable.Agent, durable.RegistrySnapshot, error) {
	var deadline <-chan struct{}
	var stop func()
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	for {
		changed := h.convChange(t.ConversationID)
		agent, registry, err := h.agent(ctx, t.ConversationID)
		if err != nil || input.Namespace == "" || input.Kind != "nested" || resolveToolFromAgent(agent, registry, input, name) != nil {
			return agent, registry, err
		}
		if !slices.ContainsFunc(agent.DeclaredNamespaces(), func(ns durable.ToolNamespace) bool { return ns.Name == input.Namespace && ns.Pending }) {
			return agent, registry, nil
		}
		if deadline == nil {
			delay := time.Minute
			if t.StartedAt != nil {
				delay -= time.Duration(h.now()-*t.StartedAt) * time.Millisecond
			}
			if delay <= 0 {
				return agent, registry, nil
			}
			deadline, stop = h.timer(delay)
		}
		select {
		case <-ctx.Done():
			return agent, registry, ctx.Err()
		case <-changed:
		case <-deadline:
			return agent, registry, nil
		}
	}
}
