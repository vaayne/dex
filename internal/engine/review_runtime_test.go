package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/durable"
)

func testBrokenAlphaExtensions(broken *atomic.Bool, attempted chan<- struct{}) func(context.Context, ExtensionRuntime) ExtensionSet {
	return func(_ context.Context, rt ExtensionRuntime) ExtensionSet {
		if rt.BotID == "alpha" && broken.Load() {
			if attempted != nil {
				select {
				case attempted <- struct{}{}:
				default:
				}
			}
			return ExtensionSet{Before: map[string][]*Extension{"unknown": {}}}
		}
		return ExtensionSet{}
	}
}

func waitObserved(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", what)
	}
}

func seedPersistentWork(t *testing.T, config Config, withQueued bool) (Ref, durable.SubmissionID, durable.SubmissionID, string) {
	t.Helper()
	a := coreEngine(t, config)
	ref := coreCreate(t, a, "alpha", coreOptions("bash"))
	gate := filepath.Join(t.TempDir(), "release")
	started := filepath.Join(t.TempDir(), "started")
	t.Cleanup(func() { _ = os.WriteFile(gate, nil, 0o600) })
	command := fmt.Sprintf("touch %q; while [ ! -f %q ]; do sleep 0.05; done; echo done", started, gate)
	running := coreSubmit(t, a, ref, "running", command, "bash")
	coreFile(t, started)
	var queuedID durable.SubmissionID
	if withQueued {
		queued := coreSubmit(t, a, ref, "queued", "queued work", "echo")
		queuedID = durable.SubmissionID(queued.ID)
	}
	w, err := a.Watch(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	target := w.Snapshot.RunTarget
	w.Close()
	if target == "" {
		t.Fatal("missing running target")
	}
	if err := a.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	return ref, durable.SubmissionID(running.ID), queuedID, target
}

func TestUserRejectsForeignStopBeforeSideEffects(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	config := Config{DataDir: t.TempDir(), Home: t.TempDir()}
	a := coreEngine(t, config)
	alpha := coreCreate(t, a, "alpha", coreOptions("bash"))
	gate := filepath.Join(t.TempDir(), "release")
	started := filepath.Join(t.TempDir(), "started")
	t.Cleanup(func() { _ = os.WriteFile(gate, nil, 0o600) })
	command := fmt.Sprintf("touch %q; while [ ! -f %q ]; do sleep 0.05; done; echo done", started, gate)
	running := coreSubmit(t, a, alpha, "running", command, "bash")
	coreFile(t, started)

	foreign := Ref{BotID: "beta", ID: alpha.ID}
	pool := a.dexOARPool()
	var foreignClosed atomic.Int32
	handle := &dexOARHandle{
		fp:       dexOARFingerprint{providerID: "p1", externalID: "foreign"},
		mcpReady: true,
		cleanup:  func() { foreignClosed.Add(1) },
	}
	if !pool.registerActive(ctx, foreign, handle, false) {
		t.Fatal("register foreign handle failed")
	}
	pool.releaseIdle(ctx, foreign, handle)

	if err := a.StopSession(ctx, foreign); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign StopSession error = %v, want ErrNotFound", err)
	}
	if foreignClosed.Load() != 0 {
		t.Errorf("foreign StopSession closed an unrelated CLI handle")
	}
	if _, _, ok := pool.lookup(foreign); !ok {
		t.Errorf("foreign StopSession removed an unrelated CLI handle")
	}

	coreCreate(t, a, "beta", coreOptions("echo"))
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := coreWait(t, running); got.Status != "done" || got.Answer != "bash: done" {
		t.Errorf("alpha did not complete after foreign StopSession: %+v", got)
	}
}

func TestUserRejectsForeignRecoveryWithoutSideEffects(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var broken atomic.Bool
	attempted := make(chan struct{}, 4)
	config := Config{DataDir: t.TempDir(), Home: t.TempDir(), Extensions: testBrokenAlphaExtensions(&broken, attempted)}
	ref, _, queuedID, target := seedPersistentWork(t, config, true)
	taskID, err := runTargetID(ref, target)
	if err != nil {
		t.Fatal(err)
	}
	broken.Store(true)
	foreign := Ref{BotID: "beta", ID: ref.ID}

	b := coreEngine(t, config)
	b.HoldScheduling()
	if err := b.Recover(ctx, []Ref{ref, foreign}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Recover with foreign ref = %v, want ErrNotFound", err)
	}
	if err := b.Recover(ctx, []Ref{ref}, RecoveryWithdrawal{Ref: foreign, RequestID: "queued"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Recover with foreign withdrawal = %v, want ErrNotFound", err)
	}
	if err := b.StartScheduling(ctx); err != nil {
		t.Fatal(err)
	}
	waitObserved(t, attempted, "failed alpha resource open")
	check := func(label string, engine *Bots) {
		t.Helper()
		task, taskErr := engine.sharedHarness.GetTask(ctx, taskID)
		if taskErr != nil || task == nil {
			t.Fatalf("%s task: task=%+v err=%v", label, task, taskErr)
		}
		if task.State.Status == durable.TaskTerminal || task.AbortRequested {
			t.Errorf("%s changed valid task: %+v", label, task)
		}
		rec, err := engine.store.Submission(ctx, queuedID)
		if err != nil || rec == nil || rec.Status != durable.SubmissionQueued {
			t.Errorf("%s changed valid queue: rec=%+v err=%v", label, rec, err)
		}
	}
	check("start", b)
	if err := b.Close(ctx); err != nil {
		t.Fatal(err)
	}
	for len(attempted) > 0 {
		<-attempted
	}
	c := coreEngine(t, config)
	c.HoldScheduling()
	if err := c.StartScheduling(ctx); err != nil {
		t.Fatal(err)
	}
	waitObserved(t, attempted, "failed alpha resource open after restart")
	check("restart", c)
}

func TestUserStopsAndDeletesBotWhenExtensionsFail(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var broken atomic.Bool
	config := Config{DataDir: t.TempDir(), Home: t.TempDir(), Extensions: testBrokenAlphaExtensions(&broken, nil)}
	ref, runningID, queuedID, _ := seedPersistentWork(t, config, true)
	broken.Store(true)

	b := coreEngine(t, config)
	beta := coreCreate(t, b, "beta", coreOptions("echo"))
	if got := coreWait(t, coreSubmit(t, b, beta, "before", "beta alive", "echo")); got.Answer != "echo: beta alive" {
		t.Fatalf("beta before alpha stop = %+v", got)
	}
	if _, err := b.History(ctx, ref, 1<<60, 1); err == nil {
		t.Fatal("precondition: failing alpha extension unexpectedly loaded")
	}
	if err := b.StopSession(ctx, ref); err != nil {
		t.Fatalf("StopSession when extensions fail = %v", err)
	}
	for _, id := range []durable.SubmissionID{runningID, queuedID} {
		rec, err := b.store.Submission(ctx, id)
		if err != nil || rec == nil || rec.Status != durable.SubmissionUnanswered {
			t.Fatalf("submission %d did not settle unanswered: rec=%+v err=%v", id, rec, err)
		}
	}
	lease, err := b.ReserveDelete(ctx, "alpha")
	if err != nil {
		t.Fatalf("ReserveDelete after StopSession: %v", err)
	}
	defer lease.Abort()
	if err := lease.CommitClose(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Create(ctx, "alpha", coreOptions("echo")); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("Create after delete = %v, want ErrItemNotFound", err)
	}
	if got := coreWait(t, coreSubmit(t, b, beta, "after", "still works", "echo")); got.Answer != "echo: still works" {
		t.Fatalf("beta after alpha delete = %+v", got)
	}
}

func TestUserStopsTaskTargetWhenExtensionsFail(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var broken atomic.Bool
	config := Config{DataDir: t.TempDir(), Home: t.TempDir(), Extensions: testBrokenAlphaExtensions(&broken, nil)}
	ref, runningID, _, target := seedPersistentWork(t, config, false)
	broken.Store(true)

	b := coreEngine(t, config)
	beta := coreCreate(t, b, "beta", coreOptions("echo"))
	if _, err := b.History(ctx, ref, 1<<60, 1); err == nil {
		t.Fatal("precondition: failing alpha extension unexpectedly loaded")
	}
	if err := b.ValidateRunTarget(ctx, ref, target); err != nil {
		t.Fatalf("ValidateRunTarget when extensions fail = %v", err)
	}
	if err := b.StopTask(ctx, ref, target); err != nil {
		t.Fatalf("StopTask when extensions fail = %v", err)
	}
	taskID, err := runTargetID(ref, target)
	if err != nil {
		t.Fatal(err)
	}
	task, err := b.sharedHarness.GetTask(ctx, taskID)
	if err != nil || task == nil || task.State.Status != durable.TaskTerminal || task.State.Outcome == nil || task.State.Outcome.Status != durable.OutcomeAborted {
		t.Fatalf("task did not settle aborted: task=%+v err=%v", task, err)
	}
	rec, err := b.store.Submission(ctx, runningID)
	if err != nil || rec == nil || rec.Status != durable.SubmissionUnanswered {
		t.Fatalf("running submission did not settle: rec=%+v err=%v", rec, err)
	}
	lease, err := b.ReserveDelete(ctx, "alpha")
	if err != nil {
		t.Fatalf("ReserveDelete after StopTask: %v", err)
	}
	defer lease.Abort()
	if err := lease.CommitClose(ctx); err != nil {
		t.Fatal(err)
	}
	if got := coreWait(t, coreSubmit(t, b, beta, "after", "beta works", "echo")); got.Answer != "echo: beta works" {
		t.Fatalf("beta after alpha delete = %+v", got)
	}
}

func TestUserDeletingBotEvictsOnlyItsIdleWarmHandles(t *testing.T) {
	t.Parallel()
	for _, hasResource := range []bool{true, false} {
		name := "without_resource"
		if hasResource {
			name = "with_resource"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			a := coreEngine(t, Config{})
			var alpha Ref
			if hasResource {
				alpha = coreCreate(t, a, "alpha", coreOptions("echo"))
			} else {
				_, h, err := a.ensureShared(ctx)
				if err != nil {
					t.Fatal(err)
				}
				conv, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless}})
				if err != nil {
					t.Fatal(err)
				}
				if err := a.bindOwner(ctx, conv.ID(), "alpha"); err != nil {
					t.Fatal(err)
				}
				alpha = Ref{BotID: "alpha", ID: int64(conv.ID())}
				if a.resources["alpha"] != nil {
					t.Fatal("precondition: alpha resource exists")
				}
			}
			beta := Ref{BotID: "beta", ID: alpha.ID + 1000}
			pool := a.dexOARPool()
			var alphaClosed, betaClosed atomic.Int32
			alphaHandle := &dexOARHandle{fp: dexOARFingerprint{providerID: "p1", externalID: "alpha"}, mcpReady: true, cleanup: func() { alphaClosed.Add(1) }}
			betaHandle := &dexOARHandle{fp: dexOARFingerprint{providerID: "p1", externalID: "beta"}, mcpReady: true, cleanup: func() { betaClosed.Add(1) }}
			for ref, h := range map[Ref]*dexOARHandle{alpha: alphaHandle, beta: betaHandle} {
				if !pool.registerActive(ctx, ref, h, false) {
					t.Fatal("registerActive failed")
				}
				pool.releaseIdle(ctx, ref, h)
			}
			lease, err := a.ReserveDelete(ctx, "alpha")
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Abort()
			if err := lease.CommitClose(ctx); err != nil {
				t.Fatal(err)
			}
			if alphaClosed.Load() != 1 {
				t.Errorf("alpha idle handle closes = %d, want 1", alphaClosed.Load())
			}
			if _, _, ok := pool.lookup(alpha); ok {
				t.Errorf("alpha idle handle remains in pool")
			}
			if betaClosed.Load() != 0 {
				t.Errorf("beta idle handle closes = %d, want 0", betaClosed.Load())
			}
			if _, _, ok := pool.lookup(beta); !ok {
				t.Errorf("beta idle handle was removed")
			}
		})
	}
}

func TestUserStopDoesNotAbortOtherBotInForeignScope(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var broken atomic.Bool
	config := Config{DataDir: t.TempDir(), Home: t.TempDir(), Extensions: testBrokenAlphaExtensions(&broken, nil)}
	a := coreEngine(t, config)
	alpha := coreCreate(t, a, "alpha", coreOptions("bash"))
	gate := filepath.Join(t.TempDir(), "release")
	started := filepath.Join(t.TempDir(), "started")
	t.Cleanup(func() { _ = os.WriteFile(gate, nil, 0o600) })
	command := fmt.Sprintf("touch %q; while [ ! -f %q ]; do sleep 0.05; done; echo done", started, gate)
	coreSubmit(t, a, alpha, "running", command, "bash")
	coreFile(t, started)
	queued := coreSubmit(t, a, alpha, "queued", "queued work", "echo")
	w, err := a.Watch(ctx, alpha)
	if err != nil {
		t.Fatal(err)
	}
	target := w.Snapshot.RunTarget
	w.Close()
	alphaTask, err := runTargetID(alpha, target)
	if err != nil {
		t.Fatal(err)
	}
	valid := coreCreate(t, a, "alpha", coreOptions("bash"))
	validGate := filepath.Join(t.TempDir(), "valid-release")
	validStarted := filepath.Join(t.TempDir(), "valid-started")
	t.Cleanup(func() { _ = os.WriteFile(validGate, nil, 0o600) })
	validCommand := fmt.Sprintf("touch %q; while [ ! -f %q ]; do sleep 0.05; done; echo done", validStarted, validGate)
	coreSubmit(t, a, valid, "valid-running", validCommand, "bash")
	coreFile(t, validStarted)
	validQueued := coreSubmit(t, a, valid, "valid-queued", "queued valid work", "echo")
	validWatch, err := a.Watch(ctx, valid)
	if err != nil {
		t.Fatal(err)
	}
	validTarget := validWatch.Snapshot.RunTarget
	validWatch.Close()
	validTask, err := runTargetID(valid, validTarget)
	if err != nil {
		t.Fatal(err)
	}
	rootConv, err := a.sharedHarness.Conversation(ctx, durable.ConversationID(alpha.ID))
	if err != nil || rootConv == nil {
		t.Fatalf("root conversation: %v", err)
	}
	var childID durable.ConversationID
	_, err = rootConv.Commit(ctx, func(tx durable.Tx) (any, error) {
		record, err := tx.CreateConversation(durable.ConversationCreate{Owner: durable.ConversationOwnership{Kind: durable.ConversationOwnedByTask, TaskID: alphaTask}})
		if err != nil {
			return nil, err
		}
		childID = record.ID
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.bindOwner(ctx, childID, "beta"); err != nil {
		t.Fatal(err)
	}
	childConv, err := a.sharedHarness.Conversation(ctx, childID)
	if err != nil || childConv == nil {
		t.Fatalf("child conversation: %v", err)
	}
	var childTaskID durable.TaskID
	_, err = childConv.Commit(ctx, func(tx durable.Tx) (any, error) {
		created, err := tx.CreateTask(harness.GenerationTask, durable.JSONObject{}, durable.TaskOptions{
			Ownership:      durable.TaskOwnership{Kind: durable.TaskOwnedByConversation},
			ConversationID: &childID,
		})
		if err == nil {
			childTaskID = created
		}
		return nil, err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Close(ctx); err != nil {
		t.Fatal(err)
	}
	broken.Store(true)
	b := coreEngine(t, config)
	b.HoldScheduling()
	if err := b.Recover(ctx, []Ref{valid}); err != nil {
		t.Fatal(err)
	}
	beta := coreCreate(t, b, "beta", coreOptions("echo"))
	if err := b.StopSession(ctx, alpha); !errors.Is(err, errOwnerConflict) || errors.Is(err, ErrNotFound) {
		t.Fatalf("StopSession with foreign child scope = %v, want ownership conflict", err)
	}
	for _, id := range []durable.TaskID{alphaTask, childTaskID} {
		task, err := b.sharedHarness.GetTask(ctx, id)
		if err != nil || task == nil || task.State.Status == durable.TaskTerminal || task.AbortRequested {
			t.Fatalf("task %d changed by rejected stop: task=%+v err=%v", id, task, err)
		}
	}
	queuedID := durable.SubmissionID(queued.ID)
	if rec, err := b.store.Submission(ctx, queuedID); err != nil || rec == nil || rec.Status != durable.SubmissionQueued {
		t.Fatalf("queued input changed by rejected stop: rec=%+v err=%v", rec, err)
	}
	if err := b.StartScheduling(ctx); err != nil {
		t.Fatal(err)
	}
	validTaskNow, err := b.sharedHarness.GetTask(ctx, validTask)
	if err != nil || validTaskNow == nil || (!validTaskNow.AbortRequested && validTaskNow.State.Status != durable.TaskTerminal) {
		t.Fatalf("existing valid recovery was cleared by rejected stop: task=%+v err=%v", validTaskNow, err)
	}
	validQueuedID := durable.SubmissionID(validQueued.ID)
	if rec, err := b.store.Submission(ctx, validQueuedID); err != nil || rec == nil || rec.Status != durable.SubmissionUnanswered {
		t.Fatalf("existing valid recovery did not withdraw queued input: rec=%+v err=%v", rec, err)
	}
	if got := coreWait(t, coreSubmit(t, b, beta, "after", "beta works", "echo")); got.Answer != "echo: beta works" {
		t.Fatalf("beta after rejected stop = %+v", got)
	}

	broken.Store(false)
	if _, err := b.History(ctx, alpha, 1<<60, 1); err != nil {
		t.Fatalf("reopen alpha after rejected stop: %v", err)
	}
	for _, id := range []durable.TaskID{alphaTask, childTaskID} {
		task, err := b.sharedHarness.GetTask(ctx, id)
		if err != nil || task == nil || task.State.Status == durable.TaskTerminal || task.AbortRequested {
			t.Fatalf("task %d changed after alpha reopened: task=%+v err=%v", id, task, err)
		}
	}
	if rec, err := b.store.Submission(ctx, queuedID); err != nil || rec == nil || rec.Status != durable.SubmissionQueued {
		t.Fatalf("queued input withdrawn after alpha reopened: rec=%+v err=%v", rec, err)
	}
	if got := coreWait(t, coreSubmit(t, b, beta, "after-open", "beta still works", "echo")); got.Answer != "echo: beta still works" {
		t.Fatalf("beta after alpha reopened = %+v", got)
	}
}
