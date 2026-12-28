package harness

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

var testDoneSignal = durable.DefineSignal("test.done", 1, func(v durable.JSONValue) error {
	obj, ok := v.(durable.JSONObject)
	if !ok {
		return errors.New("expected object")
	}
	if _, ok := obj["text"].(string); !ok {
		return errors.New("expected text string")
	}
	return nil
})

type parkRun struct {
	wake          *durable.WakeReason
	checkpoint    durable.JSONValue
	hasCheckpoint bool
}

func makeParkModels(t *testing.T, steps []aitest.ResponseStep) *ai.Models {
	t.Helper()
	models := ai.CreateModels()
	t.Cleanup(models.Close)
	faux := aitest.NewProvider(aitest.Config{
		ProviderID:      "faux",
		Models:          []aitest.ModelDefinition{{ID: "m"}},
		TokensPerSecond: 10000,
	})
	faux.SetResponses(steps)
	models.SetProvider(faux.Provider())
	return models
}

func parkToolCallMsg(name string) aitest.ResponseStep {
	return aitest.AssistantMessage(
		[]ai.AssistantContentBlock{aitest.ToolCall(name, ai.JSONObject{}, &aitest.ToolCallOptions{ID: "c1"})},
		aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)},
	)
}

func parkDoneMsg() aitest.ResponseStep {
	return aitest.AssistantMessage("done", aitest.AssistantMessageOptions{})
}

func waitForSleepingTask(ctx context.Context, t *testing.T, h Harness, convID durable.ConversationID) durable.TaskID {
	const want = durable.TaskSleeping
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		live, err := durable.Snapshot(ctx, h, LiveDoc, convID)
		if err == nil && live != nil && len(live.Tools) > 0 && live.Tools[0].TaskID != nil {
			id := *live.Tools[0].TaskID
			task, err := h.GetTask(ctx, id)
			if err == nil && task != nil && task.State.Status == want {
				return id
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for tool task to reach status %q", want)
	return 0
}

func collectToolResults(ctx context.Context, t *testing.T, conv Conversation) []ai.ToolResultMessage {
	t.Helper()
	view, err := conv.Context(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []ai.ToolResultMessage
	for _, msg := range view.Messages {
		if tr, ok := msg.(ai.ToolResultMessage); ok {
			out = append(out, tr)
		}
	}
	return out
}

func TestToolParkSignalSleepReopenAndWake(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "state.sqlite")

	var mu sync.Mutex
	var runs []parkRun
	makeReg := func() Registry {
		reg := CreateRegistry()
		ext := &durable.Extension{
			Name: "park-signal",
			Tools: []*durable.ToolRegistration{{
				Name: "ci", Parameters: durable.JSONObject{"type": "object"},
				Execute: func(execCtx context.Context, _ any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					cp, hasCP := api.Checkpoint()
					mu.Lock()
					runs = append(runs, parkRun{wake: api.Wake(), checkpoint: cp, hasCheckpoint: hasCP})
					runNum := len(runs)
					mu.Unlock()
					state, err := api.ReadSignalErased(execCtx, testDoneSignal, "done")
					if err != nil {
						return durable.ToolExecutionResult{}, err
					}
					if state != nil && !state.Expired {
						text := state.Value.(durable.JSONObject)["text"].(string)
						return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: text}}}, nil
					}
					api.Output("started\n")
					api.Diagnostic(durable.ToolDiagnostic{Severity: durable.DiagnosticInfo, Message: "run 1"})
					if err := api.Details(execCtx, durable.JSONObject{"build": runNum}); err != nil {
						return durable.ToolExecutionResult{}, err
					}
					return durable.ToolExecutionResult{
						Park: &durable.ToolPark{
							Kind:          durable.ToolParkSleep,
							Checkpoint:    durable.JSONObject{"build": runNum},
							HasCheckpoint: true,
							Signals:       []durable.SignalKey{testDoneSignal.Key("done")},
						},
					}, nil
				},
			}},
		}
		if err := reg.Install(ext); err != nil {
			t.Fatal(err)
		}
		return reg
	}

	store1, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	h1, err := OpenHarness(ctx, store1, Options{
		Registry: makeReg(),
		Models:   makeParkModels(t, []aitest.ResponseStep{parkToolCallMsg("ci"), parkDoneMsg()}),
	})
	if err != nil {
		t.Fatal(err)
	}
	change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
	conv1, err := h1.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
		Agent:     &change,
	})
	if err != nil {
		t.Fatal(err)
	}
	sub1, err := conv1.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("go")})
	if err != nil {
		t.Fatal(err)
	}
	taskID := waitForSleepingTask(ctx, t, h1, conv1.ID())

	live, err := durable.Snapshot(ctx, h1, LiveDoc, conv1.ID())
	if err != nil || live == nil || len(live.Tools) != 1 {
		t.Fatalf("live = %+v, err = %v", live, err)
	}
	if live.Tools[0].Status != ToolSlotSleeping || live.Tools[0].Output != nil {
		t.Fatalf("slot = %+v, want sleeping without output", live.Tools[0])
	}

	// Close and reopen: parked tool must remain sleeping and must NOT re-execute.
	if err := h1.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store1.Close(ctx); err != nil {
		t.Fatal(err)
	}

	store2, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store2.Close(context.WithoutCancel(ctx))
	h2, err := OpenHarness(ctx, store2, Options{
		Registry: makeReg(),
		Models:   makeParkModels(t, []aitest.ResponseStep{parkDoneMsg()}),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close(context.WithoutCancel(ctx))

	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	if len(runs) != 1 {
		mu.Unlock()
		t.Fatalf("parked tool ran %d times across reopen before signal, want 1", len(runs))
	}
	mu.Unlock()

	sigRes, err := h2.Signal(ctx, taskID, testDoneSignal, "done", durable.JSONObject{"text": "passed"})
	if err != nil || sigRes != durable.SignalDelivered {
		t.Fatalf("Signal() = %q, %v; want delivered", sigRes, err)
	}
	sub2, err := h2.Submission(ctx, sub1.ID())
	if err != nil {
		t.Fatal(err)
	}
	settled, err := sub2.Wait(ctx)
	if err != nil || settled.Status != durable.SubmissionDone {
		t.Fatalf("settled = %+v, %v", settled, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(runs) != 2 {
		t.Fatalf("runs = %d, want 2", len(runs))
	}
	if runs[0].wake != nil || runs[0].hasCheckpoint {
		t.Fatalf("first run saw wake=%+v hasCP=%v", runs[0].wake, runs[0].hasCheckpoint)
	}
	if runs[1].wake == nil || runs[1].wake.Reason != durable.WakeSignal || runs[1].wake.Signal != "test.done" || runs[1].wake.Key != "done" {
		t.Fatalf("second run wake = %+v, want signal test.done/done", runs[1].wake)
	}
	if !runs[1].hasCheckpoint {
		t.Fatalf("second run missing checkpoint")
	}

	conv2, err := h2.Conversation(ctx, conv1.ID())
	if err != nil {
		t.Fatal(err)
	}
	trs := collectToolResults(ctx, t, conv2)
	if len(trs) != 1 || trs[0].IsError {
		t.Fatalf("tool results = %+v", trs)
	}
	gotText := ai.ContentText(trs[0].Content, "|")
	if !strings.Contains(gotText, "passed") || !strings.Contains(gotText, "[info] run 1") {
		t.Fatalf("tool result text = %q, want passed and [info] run 1", gotText)
	}
	if details, ok := trs[0].Details.(durable.JSONObject); !ok || details["build"] != float64(1) {
		t.Fatalf("tool result details = %#v, want build=1", trs[0].Details)
	}
}

func TestToolParkTimeSleepAndWake(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	store, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(context.WithoutCancel(ctx))

	var clock atomic.Int64
	clock.Store(1_000)

	var mu sync.Mutex
	var wakes []*durable.WakeReason
	reg := CreateRegistry()
	if err := reg.Install(&durable.Extension{
		Name: "time-park",
		Tools: []*durable.ToolRegistration{{
			Name: "poll", Parameters: durable.JSONObject{"type": "object"},
			Execute: func(_ context.Context, _ any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
				mu.Lock()
				wakes = append(wakes, api.Wake())
				mu.Unlock()
				if api.Wake() == nil {
					until := api.Now() + 500
					return durable.ToolExecutionResult{Park: &durable.ToolPark{Kind: durable.ToolParkSleep, Until: &until}}, nil
				}
				return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "woke"}}}, nil
			},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	h, err := OpenHarness(ctx, store, Options{
		Registry: reg,
		Models:   makeParkModels(t, []aitest.ResponseStep{parkToolCallMsg("poll"), parkDoneMsg()}),
		Now:      func() float64 { return float64(clock.Load()) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(context.WithoutCancel(ctx))

	change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
	conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
		Agent:     &change,
	})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("go")})
	if err != nil {
		t.Fatal(err)
	}
	waitForSleepingTask(ctx, t, h, conv.ID())

	clock.Store(1_500)
	h.Resume()
	settled, err := sub.Wait(ctx)
	if err != nil || settled.Status != durable.SubmissionDone {
		t.Fatalf("settled = %+v, %v", settled, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(wakes) != 2 || wakes[0] != nil || wakes[1] == nil || wakes[1].Reason != durable.WakeTime {
		t.Fatalf("wakes = %+v, want [nil, time]", wakes)
	}
	trs := collectToolResults(ctx, t, conv)
	if len(trs) != 1 || trs[0].DurationMs == nil || *trs[0].DurationMs != 500 {
		t.Fatalf("durationMs = %v, want 500", trs[0].DurationMs)
	}
}

func TestToolParkWaitOnOwnedTask(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	store, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(context.WithoutCancel(ctx))

	var childID atomic.Int64
	var mu sync.Mutex
	var wakes []*durable.WakeReason
	reg := CreateRegistry()
	if err := reg.Install(&durable.Extension{
		Name: "wait-park",
		Tools: []*durable.ToolRegistration{
			{
				Name: "child_wait", Parameters: durable.JSONObject{"type": "object"},
				Execute: func(execCtx context.Context, _ any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					state, err := api.ReadSignalErased(execCtx, testDoneSignal, "child")
					if err != nil {
						return durable.ToolExecutionResult{}, err
					}
					if state != nil && !state.Expired {
						return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "child done"}}}, nil
					}
					return durable.ToolExecutionResult{
						Park: &durable.ToolPark{Kind: durable.ToolParkSleep, Signals: []durable.SignalKey{testDoneSignal.Key("child")}},
					}, nil
				},
			},
			{
				Name: "spawn", Parameters: durable.JSONObject{"type": "object"},
				Replay: durable.ReplaySafe,
				Execute: func(execCtx context.Context, _ any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					mu.Lock()
					wakes = append(wakes, api.Wake())
					mu.Unlock()
					if api.Wake() != nil {
						return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "joined"}}}, nil
					}
					key := "child-1"
					call, err := api.ExecuteToolNoWait(execCtx, "child_wait", durable.JSONObject{}, durable.NestedCallOptions{Key: &key})
					if err != nil {
						return durable.ToolExecutionResult{}, err
					}
					childID.Store(int64(call.TaskID))
					return durable.ToolExecutionResult{
						Park: &durable.ToolPark{
							Kind:   durable.ToolParkWait,
							On:     []durable.TaskID{call.TaskID},
							Policy: durable.JoinAny,
						},
					}, nil
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	h, err := OpenHarness(ctx, store, Options{
		Registry: reg,
		Models:   makeParkModels(t, []aitest.ResponseStep{parkToolCallMsg("spawn"), parkDoneMsg()}),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(context.WithoutCancel(ctx))

	// Given independent observers before the parent starts.
	watch, err := h.WatchTaskGraph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	if len(watch.Snapshot.Tasks) != 0 {
		t.Fatal("initial graph is not empty")
	}
	change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
	conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
		Agent:     &change,
	})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("go")})
	if err != nil {
		t.Fatal(err)
	}
	// When the parent waits for a sleeping child, both edges appear in one snapshot.
	var cid durable.TaskID
	next := func() TaskGraph {
		t.Helper()
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case graph, ok := <-watch.Changes:
			if !ok {
				t.Fatal("graph closed")
			}
			return graph
		}
		return TaskGraph{}
	}
	for {
		graph := next()
		cid = durable.TaskID(childID.Load())
		child := graph.Tasks[cid]
		if child.State.Status != durable.TaskSleeping || child.Owner == nil {
			continue
		}
		parent := graph.Tasks[*child.Owner]
		if parent.State.Status != durable.TaskWaiting {
			continue
		}
		if len(parent.State.On) != 1 || parent.State.On[0] != cid || parent.State.Policy != durable.JoinAny || len(child.State.Signals) != 1 {
			t.Fatalf("invalid edges: %+v", graph)
		}
		second, err := h.WatchTaskGraph(ctx)
		if err != nil {
			t.Fatal(err)
		}
		parent.State.On[0] = 0
		clear(graph.Tasks)
		if second.Snapshot.Tasks[*child.Owner].State.On[0] != cid {
			t.Fatal("shared graph")
		}
		second.Close()
		if _, open := <-second.Changes; open {
			t.Fatal("closed observer received a change")
		}
		break
	}
	sigRes, err := h.Signal(ctx, cid, testDoneSignal, "child", durable.JSONObject{"text": "go"})
	if err != nil || sigRes != durable.SignalDelivered {
		t.Fatalf("Signal(child) = %q, %v", sigRes, err)
	}
	settled, err := sub.Wait(ctx)
	if err != nil || settled.Status != durable.SubmissionDone {
		t.Fatalf("settled = %+v, %v", settled, err)
	}

	// Then terminal tasks leave the graph. Closing the runtime stops the remaining observer.
	for graph := next(); len(graph.Tasks) > 0; graph = next() {
		if child, ok := graph.Tasks[cid]; ok && child.State.Status == durable.TaskTerminal {
			t.Fatal("terminal child still in live graph")
		}
	}
	if err := h.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, open := <-watch.Changes; open {
		t.Fatal("graph open after shutdown")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(wakes) != 2 || wakes[1] == nil || wakes[1].Reason != durable.WakeTasks || len(wakes[1].Ended) != 1 || wakes[1].Ended[0] != cid {
		t.Fatalf("wakes = %+v, want tasks ended=[%d]", wakes, cid)
	}
}

func TestToolParkInvalidParksAndWrapperRules(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	until := float64(1)
	cases := []struct {
		name   string
		result durable.ToolExecutionResult
	}{
		{name: "unknown_kind", result: durable.ToolExecutionResult{Park: &durable.ToolPark{Kind: "nap", Until: &until}}},
		{name: "with_output", result: durable.ToolExecutionResult{
			Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "hi"}},
			Park:   &durable.ToolPark{Kind: durable.ToolParkSleep, Until: &until},
		}},
		{name: "empty_sleep", result: durable.ToolExecutionResult{Park: &durable.ToolPark{Kind: durable.ToolParkSleep}}},
		{name: "unowned_wait", result: durable.ToolExecutionResult{Park: &durable.ToolPark{Kind: durable.ToolParkWait, On: []durable.TaskID{1}, Policy: durable.JoinAny}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.sqlite")
			store, err := sqlite.Open(ctx, path, sqlite.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close(context.WithoutCancel(ctx))

			reg := CreateRegistry()
			if err := reg.Install(&durable.Extension{
				Name: "bad-park",
				Tools: []*durable.ToolRegistration{{
					Name: tc.name, Parameters: durable.JSONObject{"type": "object"},
					Execute: func(_ context.Context, _ any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
						return tc.result, nil
					},
				}},
			}); err != nil {
				t.Fatal(err)
			}
			h, err := OpenHarness(ctx, store, Options{
				Registry: reg,
				Models:   makeParkModels(t, []aitest.ResponseStep{parkToolCallMsg(tc.name), parkDoneMsg()}),
			})
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close(context.WithoutCancel(ctx))

			change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
			conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
				Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
				Agent:     &change,
			})
			if err != nil {
				t.Fatal(err)
			}
			sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("go")})
			if err != nil {
				t.Fatal(err)
			}
			settled, err := sub.Wait(ctx)
			if err != nil || settled.Status != durable.SubmissionDone {
				t.Fatalf("settled = %+v, %v", settled, err)
			}
			trs := collectToolResults(ctx, t, conv)
			if len(trs) != 1 || !trs[0].IsError {
				t.Fatalf("tool results = %+v, want error", trs)
			}
			if got := ai.ContentText(trs[0].Content, "|"); !strings.Contains(got, "returned an invalid park") {
				t.Fatalf("tool result = %q, want invalid park message", got)
			}
		})
	}

	t.Run("resleep_consumed_signal", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.sqlite")
		store, err := sqlite.Open(ctx, path, sqlite.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close(context.WithoutCancel(ctx))

		var runs atomic.Int64
		reg := CreateRegistry()
		if err := reg.Install(&durable.Extension{
			Name: "again",
			Tools: []*durable.ToolRegistration{{
				Name: "again", Parameters: durable.JSONObject{"type": "object"},
				Execute: func(_ context.Context, _ any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					runs.Add(1)
					return durable.ToolExecutionResult{Park: &durable.ToolPark{Kind: durable.ToolParkSleep, Signals: []durable.SignalKey{testDoneSignal.Key("k")}}}, nil
				},
			}},
		}); err != nil {
			t.Fatal(err)
		}
		h, err := OpenHarness(ctx, store, Options{
			Registry: reg,
			Models:   makeParkModels(t, []aitest.ResponseStep{parkToolCallMsg("again"), parkDoneMsg()}),
		})
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close(context.WithoutCancel(ctx))

		change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
		conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
			Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
			Agent:     &change,
		})
		if err != nil {
			t.Fatal(err)
		}
		sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("go")})
		if err != nil {
			t.Fatal(err)
		}
		taskID := waitForSleepingTask(ctx, t, h, conv.ID())
		if _, err := h.Signal(ctx, taskID, testDoneSignal, "k", durable.JSONObject{"text": "x"}); err != nil {
			t.Fatal(err)
		}
		settled, err := sub.Wait(ctx)
		if err != nil || settled.Status != durable.SubmissionDone {
			t.Fatalf("settled = %+v, %v", settled, err)
		}
		if runs.Load() != 2 {
			t.Fatalf("runs = %d, want 2", runs.Load())
		}
		trs := collectToolResults(ctx, t, conv)
		if len(trs) != 1 || !trs[0].IsError || !strings.Contains(ai.ContentText(trs[0].Content, "|"), "it already woke a wait") {
			t.Fatalf("tool result = %+v, want consumed signal error", trs)
		}
		task, err := h.GetTask(ctx, taskID)
		if err != nil || task == nil || task.State.Outcome == nil || task.State.Outcome.Status != durable.OutcomeFailed {
			t.Fatalf("task outcome = %+v, want failed", task)
		}
	})

	t.Run("wrapper_own_park_rejected_and_base_park_allowed", func(t *testing.T) {
		for _, own := range []bool{false, true} {
			path := filepath.Join(t.TempDir(), "state.sqlite")
			store, err := sqlite.Open(ctx, path, sqlite.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close(context.WithoutCancel(ctx))

			reg := CreateRegistry()
			baseTool := &durable.ToolRegistration{
				Name: "ci", Parameters: durable.JSONObject{"type": "object"},
				Execute: func(execCtx context.Context, _ any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					state, err := api.ReadSignalErased(execCtx, testDoneSignal, "done")
					if err != nil {
						return durable.ToolExecutionResult{}, err
					}
					if state != nil && !state.Expired {
						return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "wrapped"}}}, nil
					}
					return durable.ToolExecutionResult{Park: &durable.ToolPark{Kind: durable.ToolParkSleep, Signals: []durable.SignalKey{testDoneSignal.Key("done")}}}, nil
				},
			}
			if err := reg.Install(&durable.Extension{Name: "base", Tools: []*durable.ToolRegistration{baseTool}}); err != nil {
				t.Fatal(err)
			}
			if err := reg.Install(&durable.Extension{
				Name: "wrapper",
				Wraps: []durable.Wrap{durable.ToolWrap{
					Tool: "ci",
					Wrap: func(inner *durable.ToolRegistration) *durable.ToolRegistration {
						copied := *inner
						copied.Execute = func(execCtx context.Context, args any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
							res, err := inner.Execute(execCtx, args, api)
							if own && res.Park != nil {
								cloned := *res.Park
								res.Park = &cloned
							}
							return res, err
						}
						return &copied
					},
				}},
			}); err != nil {
				t.Fatal(err)
			}

			h, err := OpenHarness(ctx, store, Options{
				Registry: reg,
				Models:   makeParkModels(t, []aitest.ResponseStep{parkToolCallMsg("ci"), parkDoneMsg()}),
			})
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close(context.WithoutCancel(ctx))

			change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
			conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
				Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
				Agent:     &change,
			})
			if err != nil {
				t.Fatal(err)
			}
			sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("go")})
			if err != nil {
				t.Fatal(err)
			}
			if own {
				settled, err := sub.Wait(ctx)
				if err != nil || settled.Status != durable.SubmissionDone {
					t.Fatalf("settled = %+v, %v", settled, err)
				}
				trs := collectToolResults(ctx, t, conv)
				if len(trs) != 1 || !trs[0].IsError || !strings.Contains(ai.ContentText(trs[0].Content, "|"), "a wrapper returned a park its base did not return") {
					t.Fatalf("own wrapper park result = %+v", trs)
				}
			} else {
				taskID := waitForSleepingTask(ctx, t, h, conv.ID())
				if _, err := h.Signal(ctx, taskID, testDoneSignal, "done", durable.JSONObject{"text": "ok"}); err != nil {
					t.Fatal(err)
				}
				settled, err := sub.Wait(ctx)
				if err != nil || settled.Status != durable.SubmissionDone {
					t.Fatalf("settled = %+v, %v", settled, err)
				}
				trs := collectToolResults(ctx, t, conv)
				if len(trs) != 1 || trs[0].IsError || !strings.Contains(ai.ContentText(trs[0].Content, "|"), "wrapped") {
					t.Fatalf("pass-through wrapper park result = %+v", trs)
				}
			}
		}
	})
}

func TestToolParkCancelOnAbortAndUnofferedToolError(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	t.Run("cancel_runs_on_abort_with_checkpoint", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.sqlite")
		store, err := sqlite.Open(ctx, path, sqlite.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close(context.WithoutCancel(ctx))

		var cancelCalled atomic.Int64
		var cancelCP any
		reg := CreateRegistry()
		if err := reg.Install(&durable.Extension{
			Name: "cancel-park",
			Tools: []*durable.ToolRegistration{{
				Name: "ci", Parameters: durable.JSONObject{"type": "object"},
				Execute: func(_ context.Context, _ any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					return durable.ToolExecutionResult{
						Park: &durable.ToolPark{
							Kind:          durable.ToolParkSleep,
							Checkpoint:    durable.JSONObject{"build": 7},
							HasCheckpoint: true,
							Signals:       []durable.SignalKey{testDoneSignal.Key("done")},
						},
					}, nil
				},
				Cancel: func(_ context.Context, _ any, api durable.ToolExecutionAPI) error {
					cancelCalled.Add(1)
					cp, _ := api.Checkpoint()
					cancelCP = cp
					return nil
				},
			}},
		}); err != nil {
			t.Fatal(err)
		}
		h, err := OpenHarness(ctx, store, Options{
			Registry: reg,
			Models:   makeParkModels(t, []aitest.ResponseStep{parkToolCallMsg("ci"), parkDoneMsg()}),
		})
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close(context.WithoutCancel(ctx))

		change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
		conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
			Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
			Agent:     &change,
		})
		if err != nil {
			t.Fatal(err)
		}
		sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("go")})
		if err != nil {
			t.Fatal(err)
		}
		waitForSleepingTask(ctx, t, h, conv.ID())
		if _, err := conv.Abort(ctx, nil); err != nil {
			t.Fatal(err)
		}
		settled, err := sub.Wait(ctx)
		if err != nil || settled.Status != durable.SubmissionUnanswered {
			t.Fatalf("settled = %+v, %v", settled, err)
		}
		if cancelCalled.Load() != 1 {
			t.Fatalf("cancelCalled = %d, want 1", cancelCalled.Load())
		}
		if obj, ok := cancelCP.(durable.JSONObject); !ok || obj["build"] != float64(7) {
			t.Fatalf("cancel checkpoint = %#v, want build=7", cancelCP)
		}
		trs := collectToolResults(ctx, t, conv)
		if len(trs) != 1 || !strings.Contains(ai.ContentText(trs[0].Content, "|"), "Tool ci was aborted") {
			t.Fatalf("tool result = %+v, want aborted message", trs)
		}
	})

	t.Run("unoffered_tool_error_matches_upstream", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.sqlite")
		store, err := sqlite.Open(ctx, path, sqlite.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close(context.WithoutCancel(ctx))

		h, err := OpenHarness(ctx, store, Options{
			Registry: CreateRegistry(),
			Models:   makeParkModels(t, []aitest.ResponseStep{parkToolCallMsg("secret_tool"), parkDoneMsg()}),
		})
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close(context.WithoutCancel(ctx))

		change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
		conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
			Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
			Agent:     &change,
		})
		if err != nil {
			t.Fatal(err)
		}
		sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("go")})
		if err != nil {
			t.Fatal(err)
		}
		settled, err := sub.Wait(ctx)
		if err != nil || settled.Status != durable.SubmissionDone {
			t.Fatalf("settled = %+v, %v", settled, err)
		}
		trs := collectToolResults(ctx, t, conv)
		if len(trs) != 1 || !trs[0].IsError {
			t.Fatalf("tool results = %+v, want error", trs)
		}
		if got := ai.ContentText(trs[0].Content, "|"); !strings.Contains(got, "Tool secret_tool is not available") {
			t.Fatalf("tool result = %q, want 'Tool secret_tool is not available'", got)
		}
	})
}
