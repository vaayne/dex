package codemode

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/internal/ai"
	"github.com/vaayne/dex/internal/chord/delta"
	cm "github.com/vaayne/dex/internal/codemode"
	"github.com/vaayne/dex/internal/durable"
)

type invocation struct {
	api     durable.ToolExecutionAPI
	options ToolOptions
	start   startState
	journal journalState
	details map[int]callDetail
}

type callDetail struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Args       string `json:"args"`
	Status     string `json:"status"`
	DurationMs *int64 `json:"durationMs,omitempty"`
	Error      string `json:"error,omitempty"`
}

type completion struct {
	entry   journalEntry
	outcome cm.Outcome
	err     error
}

func (i *invocation) execute(ctx context.Context, input ToolInput) (durable.ToolExecutionResult, error) {
	parsed, err := cm.ParseCodemodeSource(input.Code)
	if err != nil {
		return durable.ToolExecutionResult{IsError: new(true), Output: []ai.ToolResultMessageContent{ai.TextContent{Text: err.Error()}}}, nil
	}
	agent, err := i.api.Agent(ctx)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	var restored *storedResult
	_, err = i.api.Commit(ctx, func(tx durable.Tx) (any, error) {
		runDoc, err := durable.TxDoc(tx, RunDoc, i.api.TaskID())
		if err != nil {
			return nil, err
		}
		r, err := durable.DecodeDoc[runState](runDoc.Snapshot())
		if err != nil {
			return nil, err
		}
		restored = r.Result
		if r.Start != nil {
			i.start = *r.Start
		}
		if restored != nil {
			return nil, nil
		}
		journal, err := durable.TxDoc(tx, JournalDoc, i.api.TaskID())
		if err != nil {
			return nil, err
		}
		i.journal, err = durable.DecodeDoc[journalState](journal.Snapshot())
		if err != nil {
			return nil, err
		}
		if r.Start != nil {
			return nil, nil
		}
		store, err := durable.TxDoc(tx, StoreDoc, i.api.ConversationID())
		if err != nil {
			return nil, err
		}
		state, err := durable.DecodeDoc[StoreState](store.Snapshot())
		if err != nil {
			return nil, err
		}
		var seed [4]byte
		_, _ = rand.Read(seed[:])
		i.start = startState{
			Version: ModuleVersion, StartedAt: i.api.Now(), Seed: binary.LittleEndian.Uint32(seed[:]),
			Fingerprint: i.options.Sandbox.Fingerprint(), MaxOutputTokens: 10_000, Store: state.Values, Catalog: catalogOf(agent),
		}
		if tokens := parsed.Options.MaxOutputTokens; tokens != nil {
			i.start.MaxOutputTokens = *tokens
		}
		if limit := parsed.Options.TimeoutMs; limit != nil {
			i.start.Deadline = new(i.start.StartedAt + float64(*limit))
		}
		for _, tool := range i.start.Catalog.Tools {
			i.start.Tools = append(i.start.Tools, tool.Declaration)
		}
		for _, ns := range i.start.Catalog.Namespaces {
			if ns.Pending {
				i.start.PendingNamespaces = append(i.start.PendingNamespaces, ns.Name)
			}
		}
		for _, name := range []string{"api", "searchTools", "describeTool"} {
			i.start.Globals = append(i.start.Globals, cm.Global{Name: name, Spread: true})
		}
		for _, global := range i.options.Globals {
			if !isDiscovery(global.Name) {
				i.start.Globals = append(i.start.Globals, cm.Global{Name: global.Name, Spread: global.Spread})
			}
		}
		return nil, setDoc(runDoc, "start", i.start)
	})
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	if restored != nil {
		return i.result(*restored), nil
	}
	if i.start.Version != ModuleVersion || i.start.Fingerprint != i.options.Sandbox.Fingerprint() {
		return durable.ToolExecutionResult{}, errors.New("code mode sandbox changed since the script began")
	}

	opts := cm.RunOptions{StartedAt: int64(i.start.StartedAt), Seed: i.start.Seed, Store: i.start.Store,
		Tools: i.start.Tools, Globals: i.start.Globals, PendingNamespaces: i.start.PendingNamespaces, Deterministic: true}
	var runCtx context.Context
	var cancelRun context.CancelFunc
	if i.start.Deadline != nil {
		deadlineMs := int64(*i.start.Deadline)
		opts.DeadlineMs = &deadlineMs
		runCtx, cancelRun = context.WithDeadline(ctx, time.UnixMilli(deadlineMs))
	} else {
		runCtx, cancelRun = context.WithCancel(ctx)
	}
	defer cancelRun()
	run, err := i.options.Sandbox.Start(runCtx, parsed.Code, opts)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	defer run.Close()
	i.details = make(map[int]callDetail)
	if err := i.replay(runCtx, run); err != nil {
		if runCtx.Err() != nil && ctx.Err() == nil {
			return i.finishTimeout(ctx, run)
		}
		if ctx.Err() == nil {
			_ = i.abortUnfinishedNested(ctx)
		}
		return durable.ToolExecutionResult{}, err
	}
	result, err := i.finish(ctx, runCtx, cancelRun, run)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	return i.result(*result), nil
}

func (i *invocation) abortUnfinishedNested(parentCtx context.Context) error {
	if aborter, ok := i.api.(interface{ AbortOwnedTasks(context.Context) error }); ok {
		return aborter.AbortOwnedTasks(parentCtx)
	}
	return nil
}

func (i *invocation) finishTimeout(parentCtx context.Context, run *cm.Run) (durable.ToolExecutionResult, error) {
	run.Close()
	if err := i.abortUnfinishedNested(parentCtx); err != nil {
		return durable.ToolExecutionResult{}, err
	}
	timeoutResult := cm.Result{
		OK:    false,
		Error: &cm.ScriptError{Kind: cm.ErrorTimeout, Message: context.DeadlineExceeded.Error()},
	}
	stored, err := i.saveResult(parentCtx, timeoutResult)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	return i.result(*stored), nil
}

func setDoc(doc *delta.Object, key string, value any) error {
	raw, err := durable.ToJSONValue(value)
	if err != nil {
		return err
	}
	return doc.Set(key, raw)
}

func (i *invocation) changeJournal(ctx context.Context, change func(*delta.Object) error) error {
	_, err := i.api.Commit(ctx, func(tx durable.Tx) (any, error) {
		doc, err := durable.TxDoc(tx, JournalDoc, i.api.TaskID())
		if err != nil {
			return nil, err
		}
		return nil, change(doc)
	})
	return err
}

func identity(call cm.Call) issuedCall {
	return issuedCall{Name: call.Name, Args: call.Args, Global: call.Global}
}

func sameCall(actual cm.Call, expected issuedCall) bool {
	return actual.Name == expected.Name && actual.Global == expected.Global && sameArgs(actual.Args, expected.Args)
}

func sameArgs(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	var left, right any
	if jsonv2.Unmarshal(a, &left) != nil || jsonv2.Unmarshal(b, &right) != nil {
		return false
	}
	first, err := jsonv2.Marshal(left, jsonv2.Deterministic(true))
	if err != nil {
		return false
	}
	second, err := jsonv2.Marshal(right, jsonv2.Deterministic(true))
	return err == nil && bytes.Equal(first, second)
}

func (i *invocation) replay(ctx context.Context, run *cm.Run) error {
	if count := i.journal.FirstIssued; count != nil && len(run.Calls()) != *count {
		return fmt.Errorf("code mode replay initially issued %d calls, expected %d", len(run.Calls()), *count)
	}
	delivered := make(map[int]bool)
	for _, entry := range i.journal.Entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		calls := run.Calls()
		if entry.ID < 1 || entry.ID > len(calls) || delivered[entry.ID] {
			return fmt.Errorf("code mode replay did not issue call %d in recorded order", entry.ID)
		}
		call := calls[entry.ID-1]
		if entry.ID <= len(i.journal.Issued) && !sameCall(call, i.journal.Issued[entry.ID-1]) {
			return fmt.Errorf("code mode replay call %d changed", entry.ID)
		}
		var outcome cm.Outcome
		switch {
		case entry.Global != nil:
			g := entry.Global
			if !sameCall(call, issuedCall{Name: g.Name, Args: g.Args, Global: true}) {
				return fmt.Errorf("code mode replay global %d changed", entry.ID)
			}
			outcome = g.Outcome.restore()
		case entry.Outcome != nil && !call.Global:
			outcome = entry.Outcome.restore()
		case !call.Global:
			// Earlier journals keep nested results on their keyed task.
			got := i.call(ctx, call)
			if got.err != nil {
				return got.err
			}
			outcome, entry.Detail = got.outcome, got.entry.Detail
		default:
			return fmt.Errorf("code mode journal has no settled outcome for global call %d", entry.ID)
		}
		if entry.Detail != nil {
			i.details[entry.ID] = *entry.Detail
		}
		if err := run.Deliver(entry.ID, int64(entry.At), outcome); err != nil {
			return err
		}
		if entry.IssuedAfter != nil && len(run.Calls()) != *entry.IssuedAfter {
			return fmt.Errorf("code mode replay call %d produced a different call count", entry.ID)
		}
		delivered[entry.ID] = true
	}
	return nil
}

func (i *invocation) finish(parentCtx, runCtx context.Context, cancelRun context.CancelFunc, run *cm.Run) (*storedResult, error) {
	done := make(chan completion)
	launched := make(map[int]bool)
	for _, entry := range i.journal.Entries {
		launched[entry.ID] = true
	}
	var callWG sync.WaitGroup
	cleanupPending := func() error {
		cancelRun()
		run.Close()
		callWG.Wait()
		if parentCtx.Err() != nil {
			return parentCtx.Err()
		}
		return i.abortUnfinishedNested(parentCtx)
	}
	handleTimeout := func() (*storedResult, error) {
		if err := cleanupPending(); err != nil {
			return nil, err
		}
		return i.saveResult(parentCtx, cm.Result{
			OK:    false,
			Error: &cm.ScriptError{Kind: cm.ErrorTimeout, Message: context.DeadlineExceeded.Error()},
		})
	}
	for {
		result, ended := run.Result()
		if ended {
			if len(run.Calls()) < len(i.journal.Issued) {
				_ = cleanupPending()
				return nil, errors.New("code mode ended before replaying all recorded calls")
			}
			if err := cleanupPending(); err != nil {
				return nil, err
			}
			return i.saveResult(parentCtx, result)
		}
		if runCtx.Err() != nil {
			if parentCtx.Err() != nil {
				cancelRun()
				callWG.Wait()
				return nil, parentCtx.Err()
			}
			return handleTimeout()
		}
		calls := run.Calls()
		prior := len(i.journal.Issued)
		if len(calls) < prior {
			_ = cleanupPending()
			return nil, errors.New("code mode replay did not reach all recorded calls")
		}
		if len(calls) > prior || i.journal.FirstIssued == nil {
			next := slices.Clone(i.journal.Issued)
			for _, call := range calls[prior:] {
				next = append(next, identity(call))
			}
			if err := i.changeJournal(parentCtx, func(doc *delta.Object) error {
				if i.journal.FirstIssued == nil {
					if err := doc.Set("firstIssued", len(calls)); err != nil {
						return err
					}
				}
				return setDoc(doc, "issued", next)
			}); err != nil {
				_ = cleanupPending()
				return nil, err
			}
			i.journal.Issued = next
			if i.journal.FirstIssued == nil {
				i.journal.FirstIssued = new(len(calls))
			}
		}
		for _, call := range calls {
			if launched[call.ID] {
				continue
			}
			if call.ID <= prior && !sameCall(call, i.journal.Issued[call.ID-1]) {
				_ = cleanupPending()
				return nil, fmt.Errorf("code mode replay call %d changed", call.ID)
			}
			if call.ID <= prior && call.Global && !isDiscovery(call.Name) {
				_ = cleanupPending()
				return nil, fmt.Errorf("code mode global %q has an unknown outcome after interruption", call.Name)
			}
			launched[call.ID] = true
			c := call
			callWG.Go(func() {
				result := i.call(runCtx, c)
				select {
				case done <- result:
				case <-runCtx.Done():
				}
			})
		}
		select {
		case <-runCtx.Done():
			if parentCtx.Err() != nil {
				cancelRun()
				callWG.Wait()
				return nil, parentCtx.Err()
			}
			return handleTimeout()
		case got := <-done:
			if got.err != nil {
				if runCtx.Err() != nil && parentCtx.Err() == nil {
					return handleTimeout()
				}
				if parentCtx.Err() == nil {
					_ = cleanupPending()
				} else {
					cancelRun()
					callWG.Wait()
				}
				return nil, got.err
			}
			if err := i.deliver(parentCtx, run, got); err != nil {
				if runCtx.Err() != nil && parentCtx.Err() == nil {
					return handleTimeout()
				}
				if parentCtx.Err() == nil {
					_ = cleanupPending()
				} else {
					cancelRun()
					callWG.Wait()
				}
				return nil, err
			}
		}
	}
}

func (i *invocation) deliver(ctx context.Context, run *cm.Run, got completion) error {
	entry := got.entry
	if err := i.changeJournal(ctx, func(doc *delta.Object) error {
		raw, err := durable.ToJSONValue(entry)
		if err != nil {
			return err
		}
		_, err = doc.Array("entries").Push(raw)
		return err
	}); err != nil {
		return err
	}
	i.journal.Entries = append(i.journal.Entries, entry)
	if entry.Detail != nil {
		i.details[entry.ID] = *entry.Detail
	}
	if err := run.Deliver(entry.ID, int64(entry.At), got.outcome); err != nil {
		return err
	}
	entry.IssuedAfter = new(len(run.Calls()))
	index := len(i.journal.Entries) - 1
	i.journal.Entries[index] = entry
	return i.changeJournal(ctx, func(doc *delta.Object) error {
		return doc.Array("entries").Object(index).Set("issuedAfter", *entry.IssuedAfter)
	})
}

func isDiscovery(name string) bool {
	return name == "api" || name == "searchTools" || name == "describeTool"
}

func (i *invocation) call(ctx context.Context, call cm.Call) completion {
	entry := journalEntry{ID: call.ID}
	if call.Global {
		outcome, err := i.global(ctx, call)
		entry.At = i.api.Now()
		entry.Global = &journalGlobal{Name: call.Name, Args: call.Args, Outcome: saveOutcome(outcome)}
		return completion{entry: entry, outcome: outcome, err: err}
	}
	row := callDetail{ID: call.ID, Name: call.Name, Args: cut(string(call.Args), 200), Status: "ok"}
	outcome, result, err := i.nested(ctx, call)
	entry.At = i.api.Now()
	if outcome.Message != nil {
		row.Status, row.Error = "error", cut(*outcome.Message, 500)
	}
	row.DurationMs = result.DurationMs
	entry.Outcome = new(saveOutcome(outcome))
	entry.Detail = &row
	return completion{entry: entry, outcome: outcome, err: err}
}

func unmarshalDiscoveryArgs(raw json.RawMessage) ([]string, string) {
	if len(raw) == 0 {
		return nil, ""
	}
	var args []string
	if err := jsonv2.Unmarshal(raw, &args); err != nil {
		return nil, err.Error()
	}
	return args, ""
}

func unmarshalToolArgs(raw json.RawMessage) (map[string]any, bool) {
	args := map[string]any{}
	if len(raw) == 0 {
		return args, true
	}
	if err := jsonv2.Unmarshal(raw, &args); err != nil || args == nil {
		return nil, false
	}
	return args, true
}

func (i *invocation) global(ctx context.Context, call cm.Call) (cm.Outcome, error) {
	if isDiscovery(call.Name) {
		args, errMsg := unmarshalDiscoveryArgs(call.Args)
		if errMsg != "" {
			return cm.Outcome{Message: &errMsg}, nil
		}
		query := ""
		if len(args) > 0 {
			query = args[0]
		}
		raw, err := jsonv2.Marshal(i.start.Catalog.discover(call.Name, query))
		return cm.Outcome{Value: raw}, err
	}
	for _, global := range i.options.Globals {
		if global.Name != call.Name || global.Execute == nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return cm.Outcome{}, err
		}
		raw, err := global.Execute(ctx, call.Args, i.api)
		if err != nil {
			if ctx.Err() != nil {
				return cm.Outcome{}, ctx.Err()
			}
			msg := err.Error()
			return cm.Outcome{Message: &msg}, nil
		}
		return cm.Outcome{Value: raw}, nil
	}
	return cm.Outcome{Message: new("unknown code mode global " + call.Name)}, nil
}

func (i *invocation) nested(ctx context.Context, call cm.Call) (cm.Outcome, durable.NestedToolExecutionResult, error) {
	var result durable.NestedToolExecutionResult
	args, ok := unmarshalToolArgs(call.Args)
	if !ok {
		return cm.Outcome{Message: new("tool parameters must be an object")}, result, nil
	}
	opts := durable.NestedCallOptions{Key: new(fmt.Sprintf("c%d", call.ID)), ArgumentsJSON: call.Args}
	if !slices.ContainsFunc(i.start.Tools, func(d cm.Declaration) bool { return d.Name == call.Name }) {
		for _, ns := range i.start.PendingNamespaces {
			if strings.HasPrefix(call.Name, ns+"__") && len(ns) > len(opts.Namespace) {
				opts.Namespace = ns
			}
		}
		if opts.Namespace == "" {
			return cm.Outcome{Message: new("tool is outside the script catalog: " + call.Name)}, result, nil
		}
	}
	nested, err := i.api.ExecuteToolNoWait(ctx, call.Name, args, opts)
	if err != nil {
		return cm.Outcome{}, result, err
	}
	result, err = nested.Result(ctx)
	if err != nil {
		return cm.Outcome{}, result, err
	}
	if result.IsError && !result.HasStructuredOutput {
		for _, diagnostic := range result.Diagnostics {
			if diagnostic.Severity == durable.DiagnosticError {
				return cm.Outcome{Message: new(diagnostic.Message)}, result, nil
			}
		}
		return cm.Outcome{Message: new(cmp.Or(ai.ContentText(result.Output), "tool returned an error"))}, result, nil
	}
	var value any = ai.ContentText(result.Output)
	if result.HasStructuredOutput {
		value = result.StructuredOutput
	}
	if len(result.Output) == 1 && !result.HasStructuredOutput {
		if image, ok := result.Output[0].(ai.ImageContent); ok {
			value = image
		}
	}
	raw, err := jsonv2.Marshal(value)
	return cm.Outcome{Value: raw}, result, err
}

func cut(text string, limit int) string {
	for at := range text {
		if at >= limit {
			return text[:at] + "..."
		}
	}
	return text
}

func (i *invocation) saveResult(ctx context.Context, result cm.Result) (*storedResult, error) {
	final := &storedResult{Result: result}
	for _, row := range i.details {
		final.Calls = append(final.Calls, row)
	}
	slices.SortFunc(final.Calls, func(a, b callDetail) int { return cmp.Compare(a.ID, b.ID) })
	_, err := i.api.Commit(ctx, func(tx durable.Tx) (any, error) {
		doc, err := durable.TxDoc(tx, RunDoc, i.api.TaskID())
		if err != nil {
			return nil, err
		}
		if result.OK && len(result.Writes) != 0 {
			store, err := durable.TxDoc(tx, StoreDoc, i.api.ConversationID())
			if err != nil {
				return nil, err
			}
			current, err := durable.DecodeDoc[StoreState](store.Snapshot())
			if err != nil {
				return nil, err
			}
			if current.Values == nil {
				current.Values = make(map[string]json.RawMessage)
			}
			for key, value := range result.Writes {
				if value == nil {
					delete(current.Values, key)
				} else {
					current.Values[key] = value
				}
			}
			if err := setDoc(store, "values", current.Values); err != nil {
				return nil, err
			}
		}
		return nil, setDoc(doc, "result", final)
	})
	return final, err
}

func (i *invocation) result(stored storedResult) durable.ToolExecutionResult {
	raw := stored.Result
	result := durable.ToolExecutionResult{IsError: new(!raw.OK), HasDetails: true, Details: map[string]any{"calls": stored.Calls}}
	budget := i.start.MaxOutputTokens
	if i.start.Version == 0 {
		budget = 10_000
	}
	status := "Script failed"
	if raw.OK {
		status = "Script completed"
	}
	wallSec := 0.0
	if i.start.StartedAt > 0 {
		wallSec = max(0, i.api.Now()-i.start.StartedAt) / 1000.0
	}
	header := fmt.Sprintf("%s\nWall time %.1f seconds\nOutput:\n", status, wallSec)
	var body []ai.ToolResultMessageContent
	addText := func(text string) {
		if int64(ai.EstimateTextTokens(text)) > budget {
			text = cut(text, int(min(budget, 1_000_000)*4))
		}
		budget = max(0, budget-int64(ai.EstimateTextTokens(text)))
		if text != "" {
			body = append(body, ai.TextContent{Text: text})
		}
	}
	for _, item := range raw.Output {
		if item.Type == cm.OutputItemImage {
			body = append(body, ai.ImageContent{Data: item.Data, MimeType: item.MimeType})
		} else {
			addText(item.Text)
		}
	}
	if raw.Error != nil {
		addText(raw.Error.Message)
	}
	if len(raw.Value) != 0 && raw.OK {
		var str string
		if json.Unmarshal(raw.Value, &str) == nil {
			addText(str)
		} else {
			addText(string(raw.Value))
		}
	}
	result.Output = append([]ai.ToolResultMessageContent{ai.TextContent{Text: header}}, body...)
	return result
}
