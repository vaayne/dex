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

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/delta"
)

type invocation struct {
	images        *imageRequests
	imagesEnabled bool
	priorCalls    int
	modelSlots    chan struct{}
	api           durable.ToolExecutionAPI
	options       ToolOptions
	start         startState
	journal       journalState
	details       map[int]callDetail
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
	outcome Outcome
	err     error
}

func (i *invocation) execute(ctx context.Context, input ToolInput) (durable.ToolExecutionResult, error) {
	parsed, err := ParseCodemodeSource(input.Code)
	if err != nil {
		return durable.ToolExecutionResult{IsError: new(true), Output: []ai.ToolResultMessageContent{ai.TextContent{Text: err.Error()}}}, nil
	}
	agent, err := i.api.Agent(ctx)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	i.imagesEnabled = i.images != nil && i.options.GenerateImages != nil && slices.ContainsFunc(agent.Callable, func(tool *durable.ToolRegistration) bool {
		return tool != nil && tool.Name == modelPrefix+"generateImages"
	})
	if !slices.ContainsFunc(agent.Callable, func(t *durable.ToolRegistration) bool { return t != nil && t.Name == modelPrefix+"classify" }) {
		i.options.Classify = nil
		i.options.decisions = nil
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
		journal, err := durable.TxDoc(tx, JournalDoc, i.api.TaskID())
		if err != nil {
			return nil, err
		}
		if i.journal, err = durable.DecodeDoc[journalState](journal.Snapshot()); err != nil || r.Start != nil {
			return nil, err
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
			Globals: []Global{{Name: "api", Spread: true}, {Name: "searchTools", Spread: true}, {Name: "describeTool", Spread: true}, {Name: "describeNamespace", Spread: true}},
		}
		i.declareGlobals(agent)
		if parsed.Options.MaxOutputTokens != nil {
			i.start.MaxOutputTokens = *parsed.Options.MaxOutputTokens
		}
		if parsed.Options.TimeoutMs != nil {
			i.start.Deadline = new(i.start.StartedAt + float64(*parsed.Options.TimeoutMs))
		}
		for _, tool := range i.start.Catalog.Tools {
			i.start.Tools = append(i.start.Tools, tool.Declaration)
		}
		return nil, setDoc(runDoc, "start", i.start)
	})
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	runCtx := ctx
	if i.start.Deadline != nil {
		var cancelRun context.CancelFunc
		runCtx, cancelRun = context.WithDeadline(ctx, time.UnixMilli(int64(*i.start.Deadline)))
		defer cancelRun()
	}

	i.priorCalls = len(i.journal.Issued)
	if restored != nil {
		if err := i.checkModelResults(runCtx, true); err != nil {
			return durable.ToolExecutionResult{}, err
		}
		return i.result(*restored), nil
	}
	if i.start.Version != ModuleVersion || i.start.Fingerprint != i.options.Sandbox.Fingerprint() {
		return durable.ToolExecutionResult{}, errors.New("code mode sandbox changed since the script began")
	}

	opts := RunOptions{
		StartedAt: int64(i.start.StartedAt), Seed: i.start.Seed, Store: i.start.Store,
		PendingNamespaces: i.start.Catalog.pending(),
		Tools:             i.start.Tools, Globals: i.start.Globals, Deterministic: true,
	}
	if i.start.Deadline != nil {
		opts.DeadlineMs = new(int64(*i.start.Deadline))
	}
	run, err := i.options.Sandbox.Start(runCtx, parsed.Code, opts)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	defer run.Close()
	i.modelSlots = make(chan struct{}, 4)
	i.details = make(map[int]callDetail)
	if err := i.replay(runCtx, run); err != nil {
		if runCtx.Err() != nil && ctx.Err() == nil {
			run.Close()
			if err := i.abortUnfinishedNested(ctx); err != nil {
				return durable.ToolExecutionResult{}, err
			}
			stored, err := i.saveTimeout(ctx)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			return i.result(*stored), nil
		}
		if ctx.Err() == nil {
			_ = i.abortUnfinishedNested(ctx)
		}
		return durable.ToolExecutionResult{}, err
	}
	result, err := i.finish(ctx, runCtx, run)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	return i.result(*result), nil
}

func (i *invocation) abortUnfinishedNested(ctx context.Context) error {
	if aborter, ok := i.api.(interface{ AbortOwnedTasks(context.Context) error }); ok {
		return aborter.AbortOwnedTasks(ctx)
	}
	return nil
}

func (i *invocation) saveTimeout(ctx context.Context) (*storedResult, error) {
	return i.saveResult(ctx, Result{
		OK:    false,
		Error: &ScriptError{Kind: ErrorTimeout, Message: context.DeadlineExceeded.Error()},
	})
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

func sameCall(actual Call, expected issuedCall) bool {
	if actual.Name != expected.Name || actual.Global != expected.Global {
		return false
	}
	if bytes.Equal(journalArgs(actual), expected.Args) {
		return true
	}
	var left, right any
	if jsonv2.Unmarshal(actual.Args, &left) != nil || jsonv2.Unmarshal(expected.Args, &right) != nil {
		return false
	}
	first, err1 := jsonv2.Marshal(left, jsonv2.Deterministic(true))
	second, err2 := jsonv2.Marshal(right, jsonv2.Deterministic(true))
	return err1 == nil && err2 == nil && bytes.Equal(first, second)
}

// Older JSON v2 journals omitted {}. Only accept that spelling when the nested
// task independently records the same tool and an empty object for this call.
func (i *invocation) checkCall(ctx context.Context, call Call, expected issuedCall) error {
	if call.Global && call.Name == decisionGlobal {
		call.Args = decisionDigest(call)
	}
	if sameCall(call, expected) {
		return nil
	}
	if call.Name == expected.Name && !call.Global && !expected.Global && expected.Args == nil && string(call.Args) == "{}" {
		if reader, ok := i.api.(interface {
			RecordedNestedTool(context.Context, string) (*ai.ToolCall, error)
		}); ok {
			prior, err := reader.RecordedNestedTool(ctx, fmt.Sprintf("c%d", call.ID))
			if err != nil {
				return err
			}
			if prior != nil && prior.Name == call.Name && prior.Arguments != nil && len(prior.Arguments) == 0 {
				return nil
			}
		}
	}
	return fmt.Errorf("code mode replay call %d changed", call.ID)
}

func (i *invocation) replay(ctx context.Context, run *Run) error {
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
		if entry.ID <= len(i.journal.Issued) {
			if err := i.checkCall(ctx, call, i.journal.Issued[entry.ID-1]); err != nil {
				return err
			}
		}
		var outcome Outcome
		switch {
		case entry.Outcome != nil:
			outcome = *entry.Outcome
			if call.Global && call.Name == decisionGlobal {
				var err error
				outcome, err = i.decisionOutcome(ctx, outcome, true)
				if err != nil {
					return err
				}
			}
		case !call.Global:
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
		if call.Global && call.Name == imageGlobal {
			var err error
			outcome, err = i.imageOutcome(ctx, outcome, true)
			if err != nil {
				return err
			}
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

// Pending tools can revoke access while the script stops. Check each receipt
// in journal order before publishing the result or committing store writes.
func (i *invocation) checkModelResults(ctx context.Context, restored bool) error {
	for _, entry := range i.journal.Entries {
		if entry.Detail == nil || entry.Outcome == nil {
			continue
		}
		var err error
		switch entry.Detail.Name {
		case imageGlobal:
			_, err = i.imageOutcome(ctx, *entry.Outcome, restored || entry.ID <= i.priorCalls)
		case decisionGlobal:
			_, err = i.decisionOutcome(ctx, *entry.Outcome, restored)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (i *invocation) finish(parentCtx, runCtx context.Context, run *Run) (*storedResult, error) {
	done := make(chan completion)
	launched := make(map[int]bool)
	for _, entry := range i.journal.Entries {
		launched[entry.ID] = true
	}
	// Stop pending calls without canceling the script deadline for the final check.
	callCtx, cancelCalls := context.WithCancel(runCtx)
	var callWG sync.WaitGroup
	cleanup := func(abortNested bool) error {
		cancelCalls()
		run.Close()
		callWG.Wait()
		if parentCtx.Err() != nil {
			return parentCtx.Err()
		}
		if abortNested {
			return i.abortUnfinishedNested(parentCtx)
		}
		return nil
	}
	onErr := func(err error) (*storedResult, error) {
		if runCtx.Err() != nil && parentCtx.Err() == nil {
			if cerr := cleanup(true); cerr != nil {
				return nil, cerr
			}
			return i.saveTimeout(parentCtx)
		}
		_ = cleanup(parentCtx.Err() == nil)
		return nil, err
	}

	for {
		if result, ended := run.Result(); ended {
			if len(run.Calls()) < len(i.journal.Issued) {
				_ = cleanup(true)
				return nil, errors.New("code mode ended before replaying all recorded calls")
			}
			if err := cleanup(true); err != nil {
				return nil, err
			}
			// A losing tool can revoke access while it handles cancellation.
			err := i.checkModelResults(runCtx, false)
			if parentCtx.Err() != nil {
				return nil, parentCtx.Err()
			}
			if runCtx.Err() != nil {
				return i.saveTimeout(parentCtx)
			}
			if err != nil {
				return nil, err
			}
			return i.saveResult(parentCtx, result)
		}
		if runCtx.Err() != nil {
			return onErr(parentCtx.Err())
		}
		calls := run.Calls()
		prior := len(i.journal.Issued)
		if len(calls) < prior {
			_ = cleanup(true)
			return nil, errors.New("code mode replay did not reach all recorded calls")
		}
		if len(calls) > prior || i.journal.FirstIssued == nil {
			next := slices.Clone(i.journal.Issued)
			for _, call := range calls[prior:] {
				if call.Global && call.Name == decisionGlobal {
					call.Args = decisionDigest(call)
				}
				next = append(next, issuedCall{Name: call.Name, Args: journalArgs(call), Global: call.Global})
			}
			if err := i.changeJournal(parentCtx, func(doc *delta.Object) error {
				if i.journal.FirstIssued == nil {
					if err := doc.Set("firstIssued", len(calls)); err != nil {
						return err
					}
				}
				return setDoc(doc, "issued", next)
			}); err != nil {
				_ = cleanup(true)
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
			if call.ID <= prior {
				if err := i.checkCall(parentCtx, call, i.journal.Issued[call.ID-1]); err != nil {
					_ = cleanup(true)
					return nil, err
				}
			}
			launched[call.ID] = true
			c := call
			callWG.Go(func() {
				res := i.call(callCtx, c)
				select {
				case done <- res:
				case <-callCtx.Done():
				}
			})
		}
		select {
		case <-runCtx.Done():
			return onErr(parentCtx.Err())
		case got := <-done:
			if got.err != nil {
				return onErr(got.err)
			}
			if err := i.deliver(parentCtx, runCtx, run, got); err != nil {
				return onErr(err)
			}
		}
	}
}

func (i *invocation) deliver(ctx, runCtx context.Context, run *Run, got completion) error {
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
	if entry.Detail != nil && entry.Detail.Name == decisionGlobal {
		var err error
		got.outcome, err = i.decisionOutcome(runCtx, got.outcome, false)
		if err != nil {
			return err
		}
	}
	if entry.Detail != nil && entry.Detail.Name == imageGlobal {
		var err error
		got.outcome, err = i.imageOutcome(runCtx, got.outcome, entry.ID <= i.priorCalls)
		if err != nil {
			return err
		}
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

func (i *invocation) call(ctx context.Context, call Call) completion {
	entry := journalEntry{ID: call.ID}
	if call.Global && call.Name != "models.classify" && call.Name != imageGlobal {
		outcome, err := i.invokeGlobal(ctx, call)
		entry.At = i.api.Now()
		entry.Outcome = &outcome
		return completion{entry: entry, outcome: outcome, err: err}
	}
	row := callDetail{ID: call.ID, Name: call.Name, Args: cut(string(call.Args), 200), Status: "ok"}
	if call.Global && (call.Name == imageGlobal || call.Name == decisionGlobal) {
		row.Args = ""
	}
	invoke := i.nested
	if call.Global {
		invoke = i.modelCall
	}
	outcome, result, err := invoke(ctx, call)
	entry.At = i.api.Now()
	if outcome.Message != nil {
		row.Status, row.Error = "error", cut(*outcome.Message, 500)
	}
	row.DurationMs = result.DurationMs
	entry.Outcome = &outcome
	entry.Detail = &row
	return completion{entry: entry, outcome: outcome, err: err}
}

func (i *invocation) discover(call Call) (Outcome, error) {
	if call.Name != "api" && call.Name != "searchTools" && call.Name != "describeTool" && call.Name != "describeNamespace" {
		return Outcome{Message: new("unknown code mode global " + call.Name)}, nil
	}
	var args []string
	if len(call.Args) > 0 {
		if err := jsonv2.Unmarshal(call.Args, &args); err != nil {
			return Outcome{Message: new(err.Error())}, nil //nolint:nilerr // script argument error is delivered to JS, not a host error
		}
	}
	query := ""
	if len(args) > 0 {
		query = args[0]
	}
	raw, err := jsonv2.Marshal(i.start.Catalog.discover(call.Name, query))
	return Outcome{Value: raw}, err
}

func (i *invocation) nested(ctx context.Context, call Call) (Outcome, durable.NestedToolExecutionResult, error) {
	var result durable.NestedToolExecutionResult
	args := map[string]any{}
	if len(call.Args) > 0 {
		if err := jsonv2.Unmarshal(call.Args, &args); err != nil || args == nil {
			return Outcome{Message: new("tool parameters must be an object")}, result, nil //nolint:nilerr // script argument error is delivered to JS, not a host error
		}
	}
	allowed := slices.ContainsFunc(i.start.Tools, func(d Declaration) bool { return d.Name == call.Name })
	namespace := ""
	if !allowed && !call.Global && !strings.HasPrefix(call.Name, "__codemode_") {
		for _, ns := range i.start.Catalog.pending() {
			if strings.HasPrefix(call.Name, ns+"__") && len(ns) > len(namespace) {
				namespace = ns
			}
		}
		allowed = namespace != ""
	}
	if call.Global {
		allowed = slices.ContainsFunc(i.start.Globals, func(g Global) bool { return "__codemode_"+g.Name == call.Name })
	}
	if !allowed {
		return Outcome{Message: new("tool is outside the script catalog: " + call.Name)}, result, nil
	}
	opts := durable.NestedCallOptions{Namespace: namespace, Key: new(fmt.Sprintf("c%d", call.ID)), ArgumentsJSON: call.Args}
	nested, err := i.api.ExecuteToolNoWait(ctx, call.Name, args, opts)
	if err != nil {
		return Outcome{}, result, err
	}
	result, err = nested.Result(ctx)
	if err != nil {
		return Outcome{}, result, err
	}
	if result.IsError && !result.HasStructuredOutput {
		for _, diagnostic := range result.Diagnostics {
			if diagnostic.Severity == durable.DiagnosticError {
				return Outcome{Message: new(diagnostic.Message)}, result, nil
			}
		}
		return Outcome{Message: new(cmp.Or(ai.ContentText(result.Output), "tool returned an error"))}, result, nil
	}
	var value any = ai.ContentText(result.Output)
	if result.HasStructuredOutput {
		value = result.StructuredOutput
	} else if len(result.Output) == 1 {
		if image, ok := result.Output[0].(ai.ImageContent); ok {
			value = image
		}
	}
	raw, err := jsonv2.Marshal(value)
	return Outcome{Value: raw}, result, err
}

func cut(text string, limit int) string {
	for at := range text {
		if at >= limit {
			return text[:at] + "..."
		}
	}
	return text
}

func (i *invocation) saveResult(ctx context.Context, result Result) (*storedResult, error) {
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
		if item.Type == OutputItemImage {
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
