package harness

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func makeTestModels(t *testing.T, steps []aitest.ResponseStep) *ai.Models {
	t.Helper()
	models := ai.CreateModels()
	t.Cleanup(models.Close)
	faux := aitest.NewProvider(aitest.Config{
		ProviderID: "faux",
		Models:     []aitest.ModelDefinition{{ID: "m", ContextWindow: 128000}},
	})
	faux.SetResponses(steps)
	models.SetProvider(faux.Provider())
	return models
}

func testToolCallMsg(tool string) ai.AssistantMessage {
	return aitest.AssistantMessage(aitest.ToolCall(tool, ai.JSONObject{}, nil), aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)})
}

func testDoneMsg() ai.AssistantMessage {
	return aitest.AssistantMessage("done", aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonStop)})
}

func openAbortTestHarness(t *testing.T, reg Registry, models durable.Models) Harness {
	t.Helper()
	store, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close(context.WithoutCancel(t.Context())) })
	h, err := OpenHarness(t.Context(), store, Options{
		Registry: reg,
		Models:   models,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = h.Close(ctx)
	})
	return h
}

func makeBlockingRegistry(t *testing.T, tools map[string]chan struct{}) Registry {
	t.Helper()
	reg := CreateRegistry()
	ext := &durable.Extension{Name: "abort-test"}
	for name, started := range tools {
		ch := started
		ext.Tools = append(ext.Tools, &durable.ToolRegistration{
			Name: name, Description: "blocks until canceled", Parameters: durable.JSONObject{"type": "object"},
			Execute: func(ctx context.Context, _ any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
				select {
				case <-ch:
				default:
					close(ch)
				}
				<-ctx.Done()
				return durable.ToolExecutionResult{}, ctx.Err()
			},
		})
	}
	if err := reg.Install(ext); err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestConversationAbortDirectWithdrawsAndWaitsForIdle(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	started := make(chan struct{})
	reg := makeBlockingRegistry(t, map[string]chan struct{}{"block": started})
	models := makeTestModels(t, []aitest.ResponseStep{testToolCallMsg("block"), testDoneMsg()})
	h := openAbortTestHarness(t, reg, models)

	change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
	conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
		Agent:     &change,
	})
	if err != nil {
		t.Fatal(err)
	}

	first, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("first")})
	if err != nil {
		t.Fatal(err)
	}
	<-started

	queuedWithdraw, err := conv.Submit(ctx, durable.SubmissionDraft{
		Type: durable.SubmissionTypeInput, WhenBusy: durable.WhenBusyFollowUp, Content: ai.UserText("drop-me"),
	})
	if err != nil {
		t.Fatal(err)
	}
	queuedKeep, err := conv.Submit(ctx, durable.SubmissionDraft{
		Type: durable.SubmissionTypeInput, WhenBusy: durable.WhenBusyFollowUp, Content: ai.UserText("keep-me"), OnAbort: durable.OnAbortKeep,
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := conv.Abort(ctx, nil)
	if err != nil {
		t.Fatalf("Abort: %v", err)
	}
	if len(res.Withdrawn) != 1 || res.Withdrawn[0].ID != queuedWithdraw.ID() || res.Withdrawn[0].ConversationID != conv.ID() {
		t.Fatalf("withdrawn=%+v want [%d on conv %d]", res.Withdrawn, queuedWithdraw.ID(), conv.ID())
	}

	if settled, err := first.Status(ctx); err != nil || settled.Status != durable.SubmissionUnanswered {
		t.Fatalf("first status=%+v err=%v", settled, err)
	}
	if dropped, err := queuedWithdraw.Status(ctx); err != nil || dropped.Status != durable.SubmissionUnanswered {
		t.Fatalf("dropped status=%+v err=%v", dropped, err)
	}
	if kept, err := queuedKeep.Status(ctx); err != nil || kept.Status != durable.SubmissionQueued {
		t.Fatalf("kept status=%+v err=%v (expected queued)", kept, err)
	}
	live, err := durable.Snapshot(ctx, h, LiveDoc, conv.ID())
	if err != nil || (live != nil && live.Run != nil) {
		t.Fatalf("expected idle live doc after Abort, got %+v err=%v", live, err)
	}
}

func TestConversationAbortOwnershipChildAndBackgroundBoundary(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	fgStarted := make(chan struct{})
	bgStarted := make(chan struct{})
	reg := makeBlockingRegistry(t, map[string]chan struct{}{
		"wait_fg": fgStarted,
		"wait_bg": bgStarted,
	})
	models := makeTestModels(t, []aitest.ResponseStep{
		testToolCallMsg("wait_fg"),
		testToolCallMsg("wait_bg"),
		testDoneMsg(),
	})
	// Install a blocking compaction hook so both owner tasks stay running until aborted.
	if err := reg.Install(&durable.Extension{
		Name: "block-owner-compaction",
		Hooks: []durable.HookRegistration{Hook(CompactionTask, &CompactionHooks{
			BeforeCompact: func(ctx context.Context, _ CompactionRequest, _ HookAPI) (*CompactionDecision, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
		})},
	}); err != nil {
		t.Fatal(err)
	}
	h := openAbortTestHarness(t, reg, models)

	change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
	rootChange := AgentChange{
		Model:      SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"}),
		Compaction: SetTo(durable.CompactionSettings{KeepRecentTokens: new(1)}),
	}
	root, err := h.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
		Agent:     &rootChange,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create a running foreground owner task and a running background owner task under root.
	rootID := root.ID()
	var fgOwnerID, bgOwnerID durable.TaskID
	_, err = root.Commit(ctx, func(tx durable.Tx) (any, error) {
		var err error
		if _, err := tx.AppendEntry(rootID, durable.EntryDraft{Kind: "pi.user", Model: []ai.Message{ai.UserMessage{Content: ai.UserText("one")}}}); err != nil {
			return nil, err
		}
		if _, err := tx.AppendEntry(rootID, durable.EntryDraft{Kind: "pi.user", Model: []ai.Message{ai.UserMessage{Content: ai.UserText("two")}}}); err != nil {
			return nil, err
		}
		fgOwnerID, err = tx.CreateTask(CompactionTask, durable.JSONObject{"reason": "manual"}, durable.TaskOptions{
			Ownership:      durable.TaskOwnership{Kind: durable.TaskOwnedByConversation},
			ConversationID: &rootID,
		})
		if err != nil {
			return nil, err
		}
		bgOwnerID, err = tx.CreateTask(CompactionTask, durable.JSONObject{"reason": "manual"}, durable.TaskOptions{
			Ownership:      durable.TaskOwnership{Kind: durable.TaskOwnedByConversation},
			ConversationID: &rootID,
			Background:     true,
		})
		return nil, err
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create child conversations owned by the foreground task and by the background task.
	fgChild, err := h.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnedByTask, TaskID: fgOwnerID},
		Agent:     &change,
	})
	if err != nil {
		t.Fatal(err)
	}
	bgChild, err := h.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnedByTask, TaskID: bgOwnerID},
		Agent:     &change,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Start a run + queued input on fgChild and on bgChild.
	if _, err := fgChild.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("fg-run")}); err != nil {
		t.Fatal(err)
	}
	<-fgStarted
	fgQueued, err := fgChild.Submit(ctx, durable.SubmissionDraft{
		Type: durable.SubmissionTypeInput, WhenBusy: durable.WhenBusyFollowUp, Content: ai.UserText("fg-queued"),
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := bgChild.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("bg-run")}); err != nil {
		t.Fatal(err)
	}
	<-bgStarted
	bgQueued, err := bgChild.Submit(ctx, durable.SubmissionDraft{
		Type: durable.SubmissionTypeInput, WhenBusy: durable.WhenBusyFollowUp, Content: ai.UserText("bg-queued"),
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Ordinary Abort (Background: false) aborts fgChild and withdraws fgQueued,
	//    but does NOT cross bgOwnerID into bgChild.
	res, err := root.Abort(ctx, nil)
	if err != nil {
		t.Fatalf("ordinary Abort: %v", err)
	}
	if len(res.Withdrawn) != 1 || res.Withdrawn[0].ID != fgQueued.ID() || res.Withdrawn[0].ConversationID != fgChild.ID() {
		t.Fatalf("ordinary Abort withdrawn=%+v want fgQueued %d on conv %d", res.Withdrawn, fgQueued.ID(), fgChild.ID())
	}
	if st, err := fgQueued.Status(ctx); err != nil || st.Status != durable.SubmissionUnanswered {
		t.Fatalf("fgQueued status=%+v err=%v", st, err)
	}
	if st, err := bgQueued.Status(ctx); err != nil || st.Status != durable.SubmissionQueued {
		t.Fatalf("bgQueued should remain queued after ordinary Abort, got %+v err=%v", st, err)
	}
	bgLive, err := durable.Snapshot(ctx, h, LiveDoc, bgChild.ID())
	if err != nil || bgLive == nil || bgLive.Run == nil {
		t.Fatalf("bgChild run should still be active after ordinary Abort, got %+v err=%v", bgLive, err)
	}

	// 2. Background Abort (Background: true) crosses bgOwnerID, aborts bgChild,
	//    withdraws bgQueued, and waits for all reached tasks to become terminal.
	bgRes, err := root.Abort(ctx, &durable.ConversationAbortOptions{Background: true})
	if err != nil {
		t.Fatalf("background Abort: %v", err)
	}
	if len(bgRes.Withdrawn) != 1 || bgRes.Withdrawn[0].ID != bgQueued.ID() || bgRes.Withdrawn[0].ConversationID != bgChild.ID() {
		t.Fatalf("background Abort withdrawn=%+v want bgQueued %d on conv %d", bgRes.Withdrawn, bgQueued.ID(), bgChild.ID())
	}
	if st, err := bgQueued.Status(ctx); err != nil || st.Status != durable.SubmissionUnanswered {
		t.Fatalf("bgQueued status=%+v err=%v", st, err)
	}
	bgLiveAfter, err := durable.Snapshot(ctx, h, LiveDoc, bgChild.ID())
	if err != nil || (bgLiveAfter != nil && bgLiveAfter.Run != nil) {
		t.Fatalf("bgChild should be idle after background Abort, got %+v err=%v", bgLiveAfter, err)
	}
}

func TestConversationAbortConcurrentEnqueue(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	started := make(chan struct{})
	reg := makeBlockingRegistry(t, map[string]chan struct{}{"block": started})
	models := makeTestModels(t, []aitest.ResponseStep{testToolCallMsg("block"), testDoneMsg()})
	h := openAbortTestHarness(t, reg, models)

	change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
	conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
		Agent:     &change,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("run")}); err != nil {
		t.Fatal(err)
	}
	<-started

	var wg sync.WaitGroup
	var sub durable.Submission
	var subErr error
	wg.Go(func() {
		sub, subErr = conv.Submit(ctx, durable.SubmissionDraft{
			Type: durable.SubmissionTypeInput, WhenBusy: durable.WhenBusyFollowUp, Content: ai.UserText("concurrent"),
		})
	})
	res, err := conv.Abort(ctx, nil)
	wg.Wait()
	if err != nil {
		t.Fatalf("Abort: %v", err)
	}
	if subErr != nil {
		// Concurrent followUp committed after run already cleared -> ConversationIdleError is valid.
		if _, ok := errors.AsType[*durable.ConversationIdleError](subErr); !ok {
			t.Fatalf("unexpected concurrent submit error: %v", subErr)
		}
		return
	}
	st, err := sub.Status(ctx)
	if err != nil {
		t.Fatalf("sub.Status: %v", err)
	}
	// Either withdrawn in Abort's commit (unanswered + listed in res.Withdrawn)
	// or committed after Abort's commit (still queued, not silently dropped).
	if st.Status == durable.SubmissionUnanswered {
		if len(res.Withdrawn) != 1 || res.Withdrawn[0].ID != sub.ID() {
			t.Fatalf("unanswered submission %d missing from Withdrawn=%+v", sub.ID(), res.Withdrawn)
		}
	} else if st.Status != durable.SubmissionQueued && st.Status != durable.SubmissionPlaced && st.Status != durable.SubmissionDone {
		t.Fatalf("unexpected concurrent submission status: %+v", st)
	}
}

func TestConversationAbortClearsRestartReasonAndRestarts(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	dbPath := filepath.Join(t.TempDir(), "state.sqlite")
	store, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close(context.WithoutCancel(ctx)) }()

	started1 := make(chan struct{})
	started2 := make(chan struct{})
	reg := makeBlockingRegistry(t, map[string]chan struct{}{
		"block1": started1,
		"block2": started2,
	})
	models := makeTestModels(t, []aitest.ResponseStep{
		testToolCallMsg("block1"),
		testToolCallMsg("block2"),
		testDoneMsg(),
	})
	h, err := OpenHarness(ctx, store, Options{
		Registry: reg,
		Models:   models,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		_ = h.Close(closeCtx)
	}()

	change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
	conv1, err := h.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
		Agent:     &change,
	})
	if err != nil {
		t.Fatal(err)
	}
	conv2, err := h.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
		Agent:     &change,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Start a blocking tool in conv1 (for Conversation.Abort) and conv2 (for Harness.AbortTask).
	if _, err := conv1.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("run1")}); err != nil {
		t.Fatal(err)
	}
	<-started1

	if _, err := conv2.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("run2")}); err != nil {
		t.Fatal(err)
	}
	<-started2

	findToolTask := func(convID durable.ConversationID) durable.TaskID {
		t.Helper()
		page, err := store.ScanTasks(ctx, durable.TaskQuery{ConversationID: &convID}, 32, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, task := range page.Items {
			if task.Kind == ToolTask.Kind() && task.State.Status == durable.TaskRunning {
				return task.ID
			}
		}
		t.Fatalf("no running ToolTask found in conversation %d", convID)
		return 0
	}

	tool1 := findToolTask(conv1.ID())
	tool2 := findToolTask(conv2.ID())

	// Stamp AbortRequested=true, AbortReason=restart, Restarts>0 on both running tool tasks.
	// Both are currently executing in h.running so the scheduler will not double-launch them.
	if _, err := conv1.Commit(ctx, func(tx durable.Tx) (any, error) {
		t1, err := tx.Task(tool1)
		if err != nil || t1 == nil {
			return nil, err
		}
		t2, err := tx.Task(tool2)
		if err != nil || t2 == nil {
			return nil, err
		}
		t1.AbortRequested = true
		t1.AbortReason = durable.AbortRestart
		t1.Restarts = 3
		t2.AbortRequested = true
		t2.AbortReason = durable.AbortRestart
		t2.Restarts = 2
		if err := tx.SaveTask(*t1); err != nil {
			return nil, err
		}
		return nil, tx.SaveTask(*t2)
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Explicit Conversation.Abort must clear AbortReason and Restarts on tool1.
	if _, err := conv1.Abort(ctx, nil); err != nil {
		t.Fatalf("conv1.Abort: %v", err)
	}

	// 2. Explicit Harness.AbortTask must upgrade tool2 (return "marked") and clear AbortReason and Restarts.
	status, err := h.AbortTask(ctx, tool2)
	if err != nil {
		t.Fatalf("h.AbortTask: %v", err)
	}
	if status != "marked" {
		t.Fatalf("AbortTask status=%q want \"marked\"", status)
	}
	if _, err := h.WaitForTask(ctx, tool2); err != nil {
		t.Fatalf("WaitForTask(tool2): %v", err)
	}
	// Cleanly finish conv2 generation before closing.
	if _, err := conv2.Abort(ctx, nil); err != nil {
		t.Fatalf("conv2.Abort: %v", err)
	}

	// Re-read persisted tasks from a fresh SQLite handle to verify durability.
	reopened, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close(context.WithoutCancel(ctx)) }()

	for _, tc := range []struct {
		name string
		id   durable.TaskID
	}{
		{name: "Conversation.Abort", id: tool1},
		{name: "Harness.AbortTask", id: tool2},
	} {
		got, err := reopened.Task(ctx, tc.id)
		if err != nil || got == nil {
			t.Fatalf("%s: reopened.Task(%d)=%v err=%v", tc.name, tc.id, got, err)
		}
		if !got.AbortRequested || got.AbortReason != "" || got.Restarts != 0 {
			t.Fatalf("%s: persisted task abortRequested=%v abortReason=%q restarts=%d (want true, \"\", 0)",
				tc.name, got.AbortRequested, got.AbortReason, got.Restarts)
		}
		if got.State.Status != durable.TaskTerminal {
			t.Fatalf("%s: persisted task status=%q want terminal", tc.name, got.State.Status)
		}
	}
}
