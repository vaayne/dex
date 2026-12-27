package harness

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/env"
	"github.com/vaayne/dex/internal/chord/delta"
	"github.com/vaayne/dex/internal/schema"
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
}

type toolCheckpoint struct {
	Phase     string             `json:"phase"`
	Arguments durable.JSONObject `json:"arguments,omitempty"`
	Replay    durable.ToolReplay `json:"replay,omitempty"`
	Tool      string             `json:"tool,omitempty"`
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

func resolveToolFromAgent(agent durable.Agent, input toolInput, name string) *durable.ToolRegistration {
	candidates := agent.Tools
	if input.Kind == "nested" {
		candidates = agent.Callable
	}
	for _, candidate := range candidates {
		if candidate.Name == name {
			return candidate
		}
	}
	return nil
}

func (h *harness) runTool(ctx context.Context, task durable.RawTask, resumed bool) error {
	input, call, err := h.readCall(ctx, task)
	if err != nil {
		return err
	}
	agent, err := h.agent(ctx, task.ConversationID)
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

	checkpoint := toolCheckpoint{Phase: "call"}
	if task.State.Checkpoint != nil {
		checkpoint, err = durable.FromJSONValue[toolCheckpoint](*task.State.Checkpoint)
		if err != nil {
			return err
		}
	}
	name := call.Name
	if checkpoint.Tool != "" {
		name = checkpoint.Tool
	}

	var args durable.JSONObject
	var tool *durable.ToolRegistration

	switch checkpoint.Phase {
	case "execute":
		args = checkpoint.Arguments
		if args == nil {
			args = durable.JSONObject{}
		}
		tool = resolveToolFromAgent(agent, input, name)
		if resumed && (checkpoint.Replay != durable.ReplaySafe || tool == nil || tool.Replay != durable.ReplaySafe) {
			return endWithStatus(Error("interrupted", fmt.Sprintf("Tool %s was interrupted and may have partially run", name)), durable.OutcomeFailed)
		}
		if tool == nil {
			return end(Error("tool_unavailable", fmt.Sprintf("Tool %s is not available", name)))
		}
	case "call":
		if input.Unoffered {
			return end(Error("tool_unavailable", fmt.Sprintf("Tool %s is not available", call.Name)))
		}
		tool = resolveToolFromAgent(agent, input, name)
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
				}
			}
		}
	default:
		return endWithStatus(Error("interrupted", "Tool execution was interrupted and its result is unknown."), durable.OutcomeFailed)
	}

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
	var prepared any = args
	if tool.PrepareArguments != nil {
		prepared, err = tool.PrepareArguments(args)
		if err != nil {
			return end(Error("invalid_arguments", err.Error()))
		}
	}
	replay := durable.ReplayUnsafe
	if tool.Replay == durable.ReplaySafe {
		replay = durable.ReplaySafe
	}
	intent := toolCheckpoint{Phase: "execute", Arguments: args, Replay: replay, Tool: name}
	if err := h.recordToolIntent(ctx, task, intent); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	streams := input.Kind == "model" || input.Progress == nil || *input.Progress
	api := newToolAPI(h, task, call.ID, executionEnv, tool, streams)
	result, err := tool.Execute(ctx, prepared, api)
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
	}
	if result.HasStructuredOutput && tool.StructuredOutputSchema != nil {
		validator, err := schema.Compile(tool.StructuredOutputSchema)
		if err != nil {
			result = Error("invalid_result", err.Error())
		} else if valid, err := validator.Check(result.StructuredOutput); err != nil || !valid {
			result = Error("invalid_result", "The tool result does not match its schema.")
		}
	}
	return endWithStatus(result, outcomeStatus)
}

// Error returns the tool error result for a harness diagnostic.
func Error(code, message string) durable.ToolExecutionResult {
	return durable.ToolExecutionResult{IsError: new(true), Diagnostics: []durable.ToolDiagnostic{{Severity: durable.DiagnosticError, Code: code, Message: message}}}
}

func findToolSlot(live *delta.Object, id durable.TaskID) *delta.Object {
	for _, key := range []string{"tools", "nestedTools"} {
		slots := live.Array(key)
		for index := range slots.Len() {
			slot := slots.Object(index)
			if slot.Get("taskId") == float64(id) {
				return slot
			}
		}
	}
	return nil
}

func (h *harness) recordToolIntent(ctx context.Context, task durable.RawTask, checkpoint toolCheckpoint) error {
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
		if slot := findToolSlot(live, task.ID); slot != nil {
			if err := slot.Set("status", string(ToolSlotRunning)); err != nil {
				return nil, err
			}
			if err := slot.Delete("output"); err != nil {
				return nil, err
			}
			_ = slot.Delete("details")
			_ = slot.Delete("diagnostics")
		}
		return nil, saveCheckpoint(tx, current, checkpoint)
	})
	return err
}

func (h *harness) abortTool(task durable.RawTask) error {
	input, call, err := h.readCall(h.ctx, task)
	if err != nil {
		return err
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
			message := ai.ToolResultMessage{
				ToolCallID: call.ID, ToolName: call.Name, Content: content, Details: result.Details,
				Usage: result.Usage, IsError: isError, Timestamp: int64(h.now()), DurationMs: duration,
			}
			entry, err := tx.AppendEntry(task.ConversationID, durable.EntryDraft{
				Kind: durable.ToolResultEntry.Kind, Model: []ai.Message{message},
				Data: durable.JSONObject{"diagnostics": result.Diagnostics}, ByTaskID: &task.ID,
			})
			if err != nil {
				return nil, err
			}
			entryID = &entry.ID
			outcome = durable.JSONObject{"kind": "model", "entryId": entry.ID}
			if status == durable.OutcomeCompleted && result.Control != nil {
				outcome["control"] = result.Control
			}
		}
		if slot := findToolSlot(live, task.ID); slot != nil {
			if err := slot.Set("status", string(ToolSlotDone)); err != nil {
				return nil, err
			}
			if entryID != nil {
				if err := slot.Set("entry", int64(*entryID)); err != nil {
					return nil, err
				}
			}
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
