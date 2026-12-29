package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

// TaskContext binds a tool invocation to its persisted initiating input.
type TaskContext struct {
	BotID           string
	ConversationID  int64
	SourceRequestID string
	AccountGrant    string
	AccountModel    ModelRef
	AccountOrigin   string
	AccountSource   string
	RunInputIDs     []string
	Key             string
}

// RunnerInfo is an execution environment that a session can select. It has no secrets.
type RunnerInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"desc,omitempty"`
	Kind        string `json:"kind"`
	// Default marks the environment of the bot. A session without a selection runs in it.
	Default bool `json:"default"`
	// Status is "available", "offline", or "unavailable: <reason>".
	Status string `json:"status"`
}

// ToolCall provides the execution context of one durable tool invocation.
// Source lookup is explicit so each tool can keep its argument validation order.
type ToolCall struct {
	api   durable.ToolExecutionAPI
	botID string
}

func BindTool(botID string, execute func(context.Context, any, ToolCall) (durable.ToolExecutionResult, error)) func(context.Context, any, durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
	return func(ctx context.Context, raw any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
		return execute(ctx, raw, ToolCall{api: api, botID: botID})
	}
}

// Source binds a tool that needs only the initiating input, not the complete run.
func (c ToolCall) Source(ctx context.Context) (TaskContext, error) {
	return sourceContext(ctx, c.api, c.botID)
}

func (c ToolCall) Context(ctx context.Context) (TaskContext, error) {
	return toolCall(ctx, c.api, c.botID)
}

// AccountContext returns the persisted grant and model of the invoking input.
func (c ToolCall) AccountContext(ctx context.Context) (TaskContext, error) {
	return accountToolContext(ctx, c.api, c.botID, true)
}

func (c ToolCall) TurnEnding(ctx context.Context, name string) (TaskContext, error) {
	return turnEndingCall(ctx, c.api, c.botID, name)
}

func (c ToolCall) AccountTurnEnding(ctx context.Context, name string) (TaskContext, error) {
	live, err := durable.Snapshot[harness.LiveState](ctx, c.api, harness.LiveDoc, c.api.ConversationID())
	if err != nil {
		return TaskContext{}, err
	}
	if live == nil || len(live.Tools) != 1 {
		return TaskContext{}, fmt.Errorf("%s must be the only tool call", name)
	}
	return accountToolContext(ctx, c.api, c.botID, true)
}

func (c ToolCall) SetCwd(ctx context.Context, path string) error {
	change := harness.AgentChange{Cwd: harness.Cleared[string]()}
	if path != "" {
		change.Cwd = harness.SetTo(path)
	}
	_, err := c.api.Commit(ctx, func(tx durable.Tx) (any, error) {
		return nil, harness.Configure(tx, c.api.ConversationID(), change)
	})
	return err
}

// JSONTool binds a typed operation to its source input and encodes the result.
func JSONTool[A, R any](botID, name, description string, schema map[string]any, present bool, invoke func(context.Context, TaskContext, A) (R, error)) *durable.ToolRegistration {
	return NewContextJSONTool(name, description, schema, present, invoke).Native(botID)
}

// ContextJSONTool is a JSON tool that needs only the trusted context of its input.
type ContextJSONTool struct {
	name, description string
	schema            map[string]any
	jsonResult        bool
	withRunInputs     bool
	decode            func(any) (func(context.Context, TaskContext) (string, error), error)
}

// WithRunInputs populates TaskContext.RunInputIDs with every input admitted to the
// current native run so closeout checks do not treat steered inputs of the same run
// as other live work.
func (t ContextJSONTool) WithRunInputs() ContextJSONTool {
	t.withRunInputs = true
	return t
}

// NewContextJSONTool binds a typed handler for native and explicitly allowed CLI calls.
func NewContextJSONTool[A, R any](name, description string, schema map[string]any, present bool, invoke func(context.Context, TaskContext, A) (R, error)) ContextJSONTool {
	tool := NewContextTextTool(name, description, schema, present, func(ctx context.Context, source TaskContext, args A) (string, error) {
		result, err := invoke(ctx, source, args)
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(result)
		return string(data), err
	})
	tool.jsonResult = true
	return tool
}

// NewContextTextTool binds a typed handler that returns plain text for native and explicitly allowed CLI calls.
func NewContextTextTool[A any](name, description string, schema map[string]any, present bool, invoke func(context.Context, TaskContext, A) (string, error)) ContextJSONTool {
	return ContextJSONTool{name: name, description: description, schema: schema, decode: func(raw any) (func(context.Context, TaskContext) (string, error), error) {
		if !present {
			return nil, errors.New("session service is unavailable")
		}
		args, err := durable.FromJSONValue[A](raw)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, source TaskContext) (string, error) {
			return invoke(ctx, source, args)
		}, nil
	}}
}

// Native registers this tool with the native engine.
func (t ContextJSONTool) Native(botID string) *durable.ToolRegistration {
	return t.native(func(ctx context.Context, api durable.ToolExecutionAPI) (TaskContext, error) {
		if t.withRunInputs {
			return toolCall(ctx, api, botID)
		}
		return sourceContext(ctx, api, botID)
	})
}

// AccountNative binds a tool to the original input's persisted account grant.
func (t ContextJSONTool) AccountNative(botID string) *durable.ToolRegistration {
	return t.native(func(ctx context.Context, api durable.ToolExecutionAPI) (TaskContext, error) {
		return accountToolContext(ctx, api, botID, t.withRunInputs)
	})
}

func accountToolContext(ctx context.Context, api durable.ToolExecutionAPI, botID string, withRunInputs bool) (TaskContext, error) {
	resolve := sourceContext
	if withRunInputs {
		resolve = toolCall
	}
	call, err := resolve(ctx, api, botID)
	if err != nil {
		return TaskContext{}, err
	}
	_, err = api.Commit(ctx, func(tx durable.Tx) (any, error) {
		sub, err := tx.SubmissionByRequest(api.ConversationID(), call.SourceRequestID)
		if err != nil {
			return nil, err
		}
		if sub == nil || sub.ConversationID != api.ConversationID() {
			return nil, errChatGrant
		}
		m, err := accountToolGrant(tx, sub, call.SourceRequestID)
		if err != nil {
			return nil, err
		}
		task, err := tx.Task(api.TaskID())
		if err != nil {
			return nil, err
		}
		if task == nil || task.ConversationID != api.ConversationID() || task.AbortRequested {
			return nil, errChatGrant
		}
		assistant, err := harness.ModelToolAssistantTx(tx, *task, api.CallID())
		if err != nil || assistant == 0 {
			return nil, errChatGrant
		}
		answer, err := tx.Entry(assistant)
		if err != nil {
			return nil, err
		}
		if answer == nil || answer.ConversationID != api.ConversationID() || len(answer.Model) != 1 {
			return nil, errChatGrant
		}
		model, ok := answer.Model[0].(ai.AssistantMessage)
		if !ok {
			return nil, errChatGrant
		}
		call.AccountGrant = m.ChatGrant
		call.AccountModel = ModelRef{Provider: model.Provider, ModelID: model.Model}
		call.AccountOrigin, call.AccountSource = m.Origin, m.Source
		return nil, nil
	})
	if err != nil {
		return TaskContext{}, err
	}
	return call, nil
}

func accountToolGrant(tx durable.Tx, sub *durable.SubmissionRecord, request string) (inputMetadata, error) {
	if sub.Type == durable.SubmissionTypeContinue {
		key := continueGrantKey(sub.ConversationID, request)
		doc, err := tx.Document(accountActionGrantAddress(key), accountActionGrants)
		if err != nil {
			return inputMetadata{}, err
		}
		receipt, err := durable.FromJSONValue[accountActionGrant](doc.Snapshot())
		if err != nil {
			return inputMetadata{}, err
		}
		if receipt.Grant == "" {
			return inputMetadata{}, errChatGrant
		}
		return inputMetadata{ChatGrant: receipt.Grant, Origin: receipt.Origin, Source: receipt.Source}, nil
	}
	if sub.Entry == nil {
		return inputMetadata{}, errChatGrant
	}
	entry, err := tx.Entry(*sub.Entry)
	if err != nil {
		return inputMetadata{}, err
	}
	if entry == nil || entry.ConversationID != sub.ConversationID || !isDexInputEntry(entry.Kind) {
		return inputMetadata{}, errChatGrant
	}
	m := metadata(entry.Data)
	if m.RequestID != request || m.ChatGrant == "" {
		return inputMetadata{}, errChatGrant
	}
	return m, nil
}

func (t ContextJSONTool) native(sourceFor func(context.Context, durable.ToolExecutionAPI) (TaskContext, error)) *durable.ToolRegistration {
	return &durable.ToolRegistration{
		Name: t.name, Description: t.description, Parameters: t.schema,

		Replay: durable.ReplaySafe,
		Execute: func(ctx context.Context, raw any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
			invoke, err := t.decode(raw)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			source, err := sourceFor(ctx, api)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			text, err := invoke(ctx, source)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: text}}}, nil
		},
	}
}

func ObjectSchema(required []string, properties map[string]any) map[string]any {
	// A nil slice encodes as null, and providers such as OpenAI reject "required": null.
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "additionalProperties": false, "required": required, "properties": properties}
}

// turnEndingCall returns the call context of a tool that ends the turn with Terminate. Native
// Terminate ends the turn only when every call of the round asks for it. The round's tool slots are
// saved before any tool starts, so a mixed round is visible here.
func turnEndingCall(ctx context.Context, api durable.ToolExecutionAPI, botID, tool string) (TaskContext, error) {
	live, err := durable.Snapshot[harness.LiveState](ctx, api, harness.LiveDoc, api.ConversationID())
	if err != nil {
		return TaskContext{}, err
	}
	if live == nil || len(live.Tools) != 1 {
		return TaskContext{}, fmt.Errorf("%s must be the only tool call", tool)
	}
	return toolCall(ctx, api, botID)
}

// callAPI is the part of a tool call API that names the call.
type callAPI interface {
	TaskID() durable.TaskID
	ConversationID() durable.ConversationID
	Memo(ctx context.Context, name string) (durable.JSONValue, bool, error)
	MemoCandidate(ctx context.Context, name string, candidate durable.JSONValue) (durable.JSONValue, error)
	Commit(ctx context.Context, change func(tx durable.Tx) (any, error), options ...durable.CommitOptions) (any, error)
}

func sourceContext(ctx context.Context, api callAPI, botID string) (TaskContext, error) {
	id, err := taskSource(ctx, api)
	if err != nil {
		return TaskContext{}, err
	}
	return TaskContext{BotID: botID, ConversationID: int64(api.ConversationID()), SourceRequestID: id, Key: fmt.Sprintf("%s/%d", botID, api.TaskID())}, nil
}

// Only tools that affect the whole run need its membership in addition to the pinned source.
func toolCall(ctx context.Context, api callAPI, botID string) (TaskContext, error) {
	call, err := sourceContext(ctx, api, botID)
	if err != nil {
		return TaskContext{}, err
	}
	call.RunInputIDs, err = runInputRequestIDs(ctx, api)
	if err != nil {
		return TaskContext{}, err
	}
	if len(call.RunInputIDs) == 0 {
		call.RunInputIDs = []string{call.SourceRequestID}
	}
	return call, nil
}

func runInputRequestIDs(ctx context.Context, api callAPI) ([]string, error) {
	val, err := api.Commit(ctx, func(tx durable.Tx) (any, error) {
		liveDoc, err := durable.TxDoc(tx, harness.LiveDoc, api.ConversationID())
		if err != nil {
			return nil, err
		}
		live, err := durable.FromJSONValue[harness.LiveState](liveDoc.Snapshot())
		if err != nil || live.Run == nil || len(live.Run.Inputs) == 0 {
			return []string(nil), err
		}
		return inputRequestIDs(tx, api.ConversationID(), live.Run.Inputs)
	})
	if err != nil {
		return nil, err
	}
	ids, _ := val.([]string)
	return ids, nil
}

// inputRequestIDs resolves only the requested submissions, in native run order.
// Never promote a later input when the initiating request is missing.
func inputRequestIDs(tx durable.Tx, convID durable.ConversationID, inputs []durable.SubmissionID) ([]string, error) {
	need := make(map[durable.SubmissionID]struct{}, len(inputs))
	found := make(map[durable.SubmissionID]string, len(inputs))
	for _, subID := range inputs {
		sub, err := tx.Submission(subID)
		if err != nil {
			return nil, err
		}
		if sub != nil && sub.Type == durable.SubmissionTypeContinue && sub.RequestID != nil && *sub.RequestID != "" && !strings.HasPrefix(*sub.RequestID, stopResumePrefix) {
			found[subID] = *sub.RequestID
			continue
		}
		need[subID] = struct{}{}
	}
	var cursor durable.Cursor
	for len(need) > 0 {
		page, err := tx.ScanEntries(durable.EntryQuery{
			ConversationID: convID,
			Order:          new(durable.ScanDescending),
		}, 100, cursor)
		if err != nil {
			return nil, err
		}
		for _, entry := range page.Items {
			if !isDexInputEntry(entry.Kind) {
				continue
			}
			data, err := durable.FromJSONValue[struct {
				RequestID string `json:"requestId"`
			}](entry.Data)
			if err != nil {
				return nil, err
			}
			if data.RequestID == "" {
				continue
			}
			sub, err := tx.SubmissionByRequest(convID, data.RequestID)
			if err != nil {
				return nil, err
			}
			if sub != nil {
				if _, ok := need[sub.ID]; ok {
					found[sub.ID] = data.RequestID
					delete(need, sub.ID)
					if len(need) == 0 {
						break
					}
				}
			}
		}
		if page.Next == nil {
			break
		}
		cursor = *page.Next
	}
	ids := make([]string, 0, len(found))
	for _, subID := range inputs {
		if reqID, ok := found[subID]; ok {
			ids = append(ids, reqID)
		}
	}
	return ids, nil
}

// taskSource returns the request ID of the input that started the run of this tool call. Steered
// inputs join the run after its first input, so the first input is the source.
func taskSource(ctx context.Context, api callAPI) (string, error) {
	memo, present, err := api.Memo(ctx, "dex.sourceRequestId")
	if err != nil {
		return "", err
	}
	if present {
		if id, ok := memo.(string); ok {
			return id, nil
		}
		return "", errors.New("task source memo is invalid")
	}
	value, err := api.Commit(ctx, func(tx durable.Tx) (any, error) {
		liveDoc, err := durable.TxDoc(tx, harness.LiveDoc, api.ConversationID())
		if err != nil {
			return nil, err
		}
		live, err := durable.FromJSONValue[harness.LiveState](liveDoc.Snapshot())
		if err != nil {
			return nil, err
		}
		if live.Run == nil || len(live.Run.Inputs) == 0 {
			return nil, errors.New("task tool has no source run")
		}
		original := live.Run.Inputs[0]
		task, err := tx.Task(api.TaskID())
		if err != nil {
			return nil, err
		}
		for task != nil && task.ID != live.Run.TaskID && task.Owner != nil {
			task, err = tx.Task(*task.Owner)
			if err != nil {
				return nil, err
			}
		}
		if task == nil || task.ID != live.Run.TaskID {
			return nil, errors.New("task tool does not belong to the source run")
		}
		ids, err := inputRequestIDs(tx, api.ConversationID(), []durable.SubmissionID{original})
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			return nil, errors.New("source run has no dex input")
		}
		return ids[0], nil
	})
	if err != nil {
		return "", err
	}
	winner, err := api.MemoCandidate(ctx, "dex.sourceRequestId", value)
	if err != nil {
		return "", err
	}
	id, ok := winner.(string)
	if !ok {
		return "", errors.New("task source memo is invalid")
	}
	return id, nil
}
func CommandEnvSchema(description string) map[string]any {
	return map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": description}
}
