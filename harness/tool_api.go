package harness

import (
	"context"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/env"
	"github.com/vaayne/dex/internal/chord/delta"
	"github.com/vaayne/dex/internal/chord/output"
)

type toolAPI struct {
	hookAPI
	call        string
	env         env.ExecutionEnv
	limits      output.Limits
	streams     bool
	interval    time.Duration
	mu          sync.Mutex
	buffer      *output.Buffer
	nested      int
	outTimer    *time.Timer
	lastFlush   time.Time
	outClosed   bool
	outFlushing bool
	outPending  bool
	outWG       sync.WaitGroup
}

func ToolOutputLimits(tool *durable.ToolRegistration) output.Limits {
	limits := output.Limits{MaxBytes: 50 * 1024, MaxLines: 2_000, Retain: string(durable.RetainHead)}
	if tool.OutputLimits != nil {
		if tool.OutputLimits.MaxBytes != nil {
			limits.MaxBytes = max(0, *tool.OutputLimits.MaxBytes)
		}
		if tool.OutputLimits.MaxLines != nil {
			limits.MaxLines = max(0, *tool.OutputLimits.MaxLines)
		}
		if tool.OutputLimits.Retain != "" {
			limits.Retain = string(tool.OutputLimits.Retain)
		}
	}
	return limits
}

func newToolAPI(h *harness, task durable.RawTask, call string, environment env.ExecutionEnv, tool *durable.ToolRegistration, streams bool) *toolAPI {
	limits := ToolOutputLimits(tool)
	intervalMs := h.settings().Progress.PartialIntervalMs
	if intervalMs <= 0 {
		intervalMs = 100
	}
	return &toolAPI{
		hookAPI:  hookAPI{h, task},
		call:     call,
		env:      environment,
		limits:   limits,
		streams:  streams,
		interval: time.Duration(intervalMs) * time.Millisecond,
		buffer:   output.NewOutputBuffer(limits),
	}
}

func (a *toolAPI) Env() env.ExecutionEnv { return a.env }
func (a *toolAPI) Now() float64          { return a.now() }

func (a *toolAPI) Agent(ctx context.Context) (durable.Agent, error) {
	return a.agent(ctx, a.ConversationID())
}

func (a *toolAPI) Commit(ctx context.Context, update func(durable.Tx) (any, error), options ...durable.CommitOptions) (any, error) {
	return a.commit(ctx, update, options...)
}

func (a *toolAPI) Output(value any, skips ...env.ShellOutputSkip) {
	a.mu.Lock()
	var skip *output.Skip
	if len(skips) > 0 {
		skip = new(output.Skip(skips[0]))
	}
	_, _ = a.buffer.Push(value, skip)
	if !a.streams || a.outClosed {
		a.mu.Unlock()
		return
	}
	a.outPending = true
	a.scheduleOutputFlushLocked()
	a.mu.Unlock()
}

func (a *toolAPI) scheduleOutputFlushLocked() {
	if a.outClosed || !a.outPending || a.outFlushing {
		return
	}
	wait := a.interval - time.Since(a.lastFlush)
	if a.lastFlush.IsZero() || wait <= 0 {
		if a.outTimer != nil {
			a.outTimer.Stop()
			a.outTimer = nil
		}
		a.outFlushing = true
		a.outPending = false
		text := a.buffer.Snapshot().Text
		a.lastFlush = time.Now()
		a.outWG.Go(func() {
			a.writeOutputSlot(text)
			a.mu.Lock()
			a.outFlushing = false
			if a.outPending && !a.outClosed {
				a.scheduleOutputFlushLocked()
			}
			a.mu.Unlock()
		})
		return
	}
	if a.outTimer == nil {
		a.outTimer = time.AfterFunc(wait, func() {
			a.mu.Lock()
			a.outTimer = nil
			a.scheduleOutputFlushLocked()
			a.mu.Unlock()
		})
	}
}

func (a *toolAPI) writeOutputSlot(text string) {
	_, _ = a.commit(a.ctx, func(tx durable.Tx) (any, error) {
		current, err := tx.Task(a.TaskID())
		if err != nil || current == nil || current.State.Status != durable.TaskRunning {
			return nil, err
		}
		live, err := durable.TxDoc(tx, LiveDoc, a.ConversationID())
		if err != nil {
			return nil, err
		}
		if slot := findToolSlot(live, a.TaskID()); slot != nil {
			return nil, slot.Set("output", text)
		}
		return nil, nil
	}, durable.CommitOptions{Persistence: durable.PersistDeferred})
}

func (a *toolAPI) stopOutputFlush() {
	a.mu.Lock()
	a.outClosed = true
	a.outPending = false
	if a.outTimer != nil {
		a.outTimer.Stop()
		a.outTimer = nil
	}
	a.mu.Unlock()
	a.outWG.Wait()
}

func (a *toolAPI) AbortOwnedTasks(ctx context.Context) error {
	liveTasks, err := a.scanLiveTasks(ctx)
	if err != nil {
		return err
	}
	var owned []durable.TaskID
	for _, task := range liveTasks {
		if task.Owner != nil && *task.Owner == a.TaskID() {
			owned = append(owned, task.ID)
			if _, err := a.AbortTask(ctx, task.ID); err != nil {
				return err
			}
		}
	}
	for _, id := range owned {
		if _, err := a.WaitForTask(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (a *toolAPI) OutputWindow() *env.ShellOutputWindow {
	if a.limits.Retain != string(durable.RetainTail) {
		return nil
	}
	return &env.ShellOutputWindow{MaxBytes: a.limits.MaxBytes, MaxLines: a.limits.MaxLines, BytesPerSecond: output.ProgressBytesPerSecond}
}

func (a *toolAPI) RetainedOutput() (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.buffer.Snapshot()
	return out.Text, out.DroppedBytes > 0
}

func (a *toolAPI) Memo(ctx context.Context, key string) (durable.JSONValue, bool, error) {
	task, err := a.GetTask(ctx, a.TaskID())
	if err != nil || task == nil {
		return nil, false, err
	}
	value, ok := task.Memos[key]
	return value, ok, nil
}

func (a *toolAPI) MemoCandidate(ctx context.Context, key string, value durable.JSONValue) (durable.JSONValue, error) {
	if err := durable.CheckIdentity("Document key", key); err != nil {
		return nil, err
	}
	return a.commit(ctx, func(tx durable.Tx) (any, error) {
		task, err := tx.Task(a.TaskID())
		if err != nil {
			return nil, err
		}
		if task == nil || task.AbortRequested || task.State.Status != durable.TaskRunning {
			return nil, fmt.Errorf("task %d is unavailable", a.TaskID())
		}
		if prior, ok := task.Memos[key]; ok {
			return prior, nil
		}
		if task.Memos == nil {
			task.Memos = make(durable.JSONObject)
		}
		task.Memos[key] = value
		return value, tx.SaveTask(*task)
	})
}

func nestedAddress(parent durable.TaskID, key string) durable.DocumentAddress {
	return durable.DocumentAddress{Kind: "pi.tool.nested-call", Scope: durable.DocumentRecordScope{Kind: durable.ScopeTask, TaskID: parent}, Key: &key}
}

func nestedDocument(tx durable.Tx, parent durable.TaskID, key string) (*delta.Object, error) {
	return tx.Document(nestedAddress(parent, key), durable.DocumentDefinition{
		Kind: "pi.tool.nested-call", Version: 1,
		Initial: func() (durable.JSONObject, error) { return durable.JSONObject{}, nil },
	})
}

func validateKey(key string) error {
	if key == "" || key == "__proto__" || strings.Contains(key, "/") {
		return fmt.Errorf("invalid nested call key %q", key)
	}
	if key[0] >= '1' && key[0] <= '9' && strings.Trim(key, "0123456789") == "" {
		return fmt.Errorf("numeric nested call key %q is reserved", key)
	}
	return durable.CheckIdentity("Document key", key)
}

func (a *toolAPI) ExecuteToolNoWait(ctx context.Context, name string, args map[string]any, options ...durable.NestedCallOptions) (durable.NestedToolCall, error) {
	var option durable.NestedCallOptions
	if len(options) > 0 {
		option = options[0]
	}
	var key string
	if option.Key != nil {
		key = *option.Key
		if err := validateKey(key); err != nil {
			return durable.NestedToolCall{}, err
		}
	} else {
		a.mu.Lock()
		a.nested++
		key = strconv.Itoa(a.nested)
		a.mu.Unlock()
	}
	canonical, err := durable.ToJSONObject(args)
	if err != nil {
		return durable.NestedToolCall{}, err
	}
	input := toolInput{
		Kind: "nested", Parent: a.TaskID(), ParentCallID: a.call, Key: key,
		Call: &ai.ToolCall{ID: a.call + "/" + key, Name: name, Arguments: canonical}, Progress: option.Progress,
	}
	var id durable.TaskID
	_, err = a.commit(ctx, func(tx durable.Tx) (any, error) {
		parent, err := tx.Task(a.TaskID())
		if err != nil {
			return nil, err
		}
		if parent == nil || parent.AbortRequested || parent.State.Status != durable.TaskRunning {
			return nil, context.Canceled
		}
		doc, err := nestedDocument(tx, a.TaskID(), key)
		if err != nil {
			return nil, err
		}
		if prior, ok := doc.Get("taskId").(float64); ok {
			id = durable.TaskID(prior)
			task, err := tx.Task(id)
			if err != nil {
				return nil, err
			}
			if task == nil || doc.Get("kind") == "task" {
				return nil, fmt.Errorf("nested call %q has an invalid receipt", key)
			}
			existing, err := durable.FromJSONValue[toolInput](task.Input)
			if err != nil {
				return nil, err
			}
			if existing.Call == nil || existing.Call.Name != name || !reflect.DeepEqual(existing.Call.Arguments, canonical) {
				return nil, fmt.Errorf("nested call %q was already made with another tool or arguments", key)
			}
			return nil, nil
		}
		id, err = createToolTask(tx, a.ConversationID(), a.TaskID(), input)
		if err != nil {
			return nil, err
		}
		if err := doc.Set("kind", "nested"); err != nil {
			return nil, err
		}
		if err := doc.Set("taskId", int64(id)); err != nil {
			return nil, err
		}
		live, err := durable.TxDoc(tx, LiveDoc, a.ConversationID())
		if err != nil {
			return nil, err
		}
		slotVal, err := durable.ToJSONValue(NestedToolSlot{
			CallID: input.Call.ID, Name: name, Status: ToolSlotPending,
			ParentCallID: a.call, ParentTaskID: a.TaskID(), TaskID: id, Arguments: canonical,
		})
		if err != nil {
			return nil, err
		}
		if live.Get("nestedTools") == nil {
			return nil, live.Set("nestedTools", []any{slotVal})
		}
		_, err = live.Array("nestedTools").Push(slotVal)
		return nil, err
	})
	if err != nil {
		return durable.NestedToolCall{}, err
	}
	return durable.NestedToolCall{TaskID: id, Result: func(ctx context.Context) (durable.NestedToolExecutionResult, error) {
		task, err := a.WaitForTask(ctx, id)
		if err != nil {
			return durable.NestedToolExecutionResult{}, err
		}
		doc, err := a.Snapshot(ctx, nestedAddress(a.TaskID(), key), durable.CurrentDocumentPoint)
		if err != nil {
			return durable.NestedToolExecutionResult{}, err
		}
		if doc == nil || doc.Value["result"] == nil {
			message := "Nested tool result is unavailable."
			if outcome := task.State.Outcome; outcome != nil && outcome.Error != nil {
				message = outcome.Error.Message
			}
			return durable.NestedToolExecutionResult{TaskID: id, IsError: true, Diagnostics: Error("tool_result", message).Diagnostics}, nil
		}
		return readNestedResult(doc.Value["result"])
	}}, nil
}

func readNestedResult(raw any) (durable.NestedToolExecutionResult, error) {
	value, ok := raw.(durable.JSONObject)
	if !ok {
		return durable.NestedToolExecutionResult{}, fmt.Errorf("invalid nested tool receipt")
	}
	type nestedWire struct {
		TaskID      durable.TaskID           `json:"taskId"`
		Structured  bool                     `json:"structured"`
		IsError     bool                     `json:"isError"`
		Diagnostics []durable.ToolDiagnostic `json:"diagnostics"`
		Usage       *ai.Usage                `json:"usage"`
		DurationMs  *int64                   `json:"durationMs"`
	}
	wire, err := durable.FromJSONValue[nestedWire](value)
	out, present := value["structuredOutput"]
	details, hasDetails := value["details"]
	return durable.NestedToolExecutionResult{
		TaskID: wire.TaskID, Structured: wire.Structured, StructuredOutput: out, HasStructuredOutput: present,
		IsError: wire.IsError, Details: details, HasDetails: hasDetails, Diagnostics: wire.Diagnostics,
		Usage: wire.Usage, DurationMs: wire.DurationMs,
	}, err
}
