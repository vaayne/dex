package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/durable"
)

func TestUserLateTaskStopLeavesSuccessorRunning(t *testing.T) {
	t.Parallel()
	// Given a finished task and a successor running in the same session.
	config := Config{DataDir: t.TempDir(), Home: t.TempDir()}
	a := coreEngine(t, config)
	ref := coreCreate(t, a, "alpha", coreOptions("bash"))
	firstStarted := filepath.Join(config.DataDir, "first-started")
	firstRelease := filepath.Join(config.DataDir, "first-release")
	first := coreSubmit(t, a, ref, "first", "touch '"+firstStarted+"'; until test -f '"+firstRelease+"'; do sleep 0.01; done; printf first", "bash")
	coreFile(t, firstStarted)
	w, err := a.Watch(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	target := w.Snapshot.RunTarget
	w.Close()
	nextStarted := filepath.Join(config.DataDir, "next-started")
	nextRelease := filepath.Join(config.DataDir, "next-release")
	next := coreSubmit(t, a, ref, "next", "touch '"+nextStarted+"'; until test -f '"+nextRelease+"'; do sleep 0.01; done; printf next", "bash")
	if err := os.WriteFile(firstRelease, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	coreFile(t, nextStarted)

	// When the exact Stop arrives after the target has ended, it reports no effect.
	if err := a.StopTask(t.Context(), ref, target); !errors.Is(err, ErrStaleRunTarget) {
		t.Errorf("late Stop: got %v, want %v", err, ErrStaleRunTarget)
	}

	// Then neither the completed answer nor the successor's answer is lost.
	if err := os.WriteFile(nextRelease, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := coreWait(t, first); got.Answer != "bash: first" {
		t.Fatalf("first: %+v", got)
	}
	if got := coreWait(t, next); got.Answer != "bash: next" {
		t.Fatalf("successor: %+v", got)
	}
}

func TestUserMainStopResumesNativeInboxAfterRestart(t *testing.T) {
	t.Parallel()
	// Given a run with a follow-up whose execution is durable but has not started.
	config := Config{DataDir: t.TempDir(), Home: t.TempDir()}
	a := coreEngine(t, config)
	ref := coreCreate(t, a, "alpha", coreOptions("bash"))
	started := filepath.Join(config.DataDir, "started")
	first := coreSubmit(t, a, ref, "first", "touch '"+started+"'; exec sleep 60", "bash")
	coreFile(t, started)
	next := coreSubmit(t, a, ref, "next", "printf next", "bash")
	w, err := a.Watch(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	target := w.Snapshot.RunTarget
	w.Close()
	id, err := runTargetID(ref, target)
	if err != nil {
		t.Fatal(err)
	}

	// When the host stops after AbortTask but before the Inbox boundary.
	h, err := a.harness(t.Context(), ref.BotID)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := h.AbortTask(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := h.WaitForTask(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got := coreWait(t, first); got.Status != "unanswered" || got.Reason != "aborted" {
		t.Fatalf("first run: %+v", got)
	}
	if record, err := next.native.Status(ctx); err != nil || record.Status != durable.SubmissionQueued {
		t.Fatalf("PiG AbortTask must preserve the idle Inbox: %+v, %v", record, err)
	}
	if err := a.Close(ctx); err != nil {
		t.Fatal(err)
	}

	// Then replay of the durable stop intent starts the queued input once, with the same native ID.
	a = coreEngine(t, config)
	for range 2 {
		if err := a.StopTask(ctx, ref, target); !errors.Is(err, ErrStaleRunTarget) {
			t.Fatalf("replay of an already aborted task: %v", err)
		}
	}
	replayed := coreSubmit(t, a, ref, "next", "printf different", "bash")
	if got := coreWait(t, replayed); replayed.ID != next.ID || got.Answer != "bash: next" {
		t.Fatalf("replayed native input: id=%d; outcome=%+v", replayed.ID, got)
	}
}

func TestUserMainStopTaskKeepsQueuedInputUntilDependenciesRecover(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	// Given an aborted-pending foreground run with a native follow-up queued, then broken dependencies.
	var broken atomic.Bool
	attempted := make(chan struct{}, 4)
	config := Config{DataDir: t.TempDir(), Home: t.TempDir(), Extensions: testBrokenAlphaExtensions(&broken, attempted)}
	ref, runningID, queuedID, target := seedPersistentWork(t, config, true)
	broken.Store(true)

	b := coreEngine(t, config)
	taskID, err := runTargetID(ref, target)
	if err != nil {
		t.Fatal(err)
	}
	convID := durable.ConversationID(ref.ID)
	countContinues := func() int {
		t.Helper()
		count := 0
		var cursor durable.Cursor
		for {
			page, err := b.store.ScanSubmissions(ctx, durable.SubmissionQuery{ConversationID: &convID}, 100, cursor)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range page.Items {
				if item.Type == durable.SubmissionTypeContinue && item.RequestID != nil &&
					strings.HasPrefix(*item.RequestID, stopResumePrefix) {
					count++
				}
			}
			if page.Next == nil {
				return count
			}
			cursor = *page.Next
		}
	}

	// When StopTask aborts the target while dependency loading keeps failing.
	stopCtx, stopCancel := context.WithTimeout(ctx, 15*time.Second)
	defer stopCancel()
	stopErr := b.StopTask(stopCtx, ref, target)
	if stopErr == nil || errors.Is(stopErr, context.DeadlineExceeded) || errors.Is(stopErr, context.Canceled) ||
		errors.Is(stopErr, ErrStaleRunTarget) {
		t.Fatalf("StopTask under broken dependencies error = %v, want explicit dependency error (not timeout/stale)", stopErr)
	}
	if !errors.Is(stopErr, harness.ErrDependencyUnavailable) && !strings.Contains(stopErr.Error(), "unknown built-in") {
		t.Fatalf("StopTask error is not a dependency error: %v", stopErr)
	}
	task, err := b.sharedHarness.GetTask(ctx, taskID)
	if err != nil || task == nil || task.State.Status != durable.TaskTerminal ||
		task.State.Outcome == nil || task.State.Outcome.Status != durable.OutcomeAborted {
		t.Fatalf("target task not aborted during dependency failure: task=%+v err=%v", task, err)
	}
	runningRec, err := b.store.Submission(ctx, runningID)
	if err != nil || runningRec == nil || runningRec.Status != durable.SubmissionUnanswered {
		t.Fatalf("running submission did not settle unanswered: rec=%+v err=%v", runningRec, err)
	}
	queuedRec, err := b.store.Submission(ctx, queuedID)
	if err != nil || queuedRec == nil || queuedRec.Status != durable.SubmissionQueued || queuedRec.Answer != nil {
		t.Fatalf("queued input lost or executed during dependency failure: rec=%+v err=%v", queuedRec, err)
	}
	if n := countContinues(); n != 0 {
		t.Fatalf("Continue submissions during dependency failure = %d, want 0", n)
	}

	// When dependencies recover and the same target is replayed repeatedly.
	broken.Store(false)
	for range 3 {
		replayCtx, replayCancel := context.WithTimeout(ctx, 15*time.Second)
		replayErr := b.StopTask(replayCtx, ref, target)
		replayCancel()
		if replayErr != nil && !errors.Is(replayErr, ErrStaleRunTarget) {
			t.Fatalf("StopTask replay after dependency recovery = %v", replayErr)
		}
	}

	// Then the original native queued submission runs exactly once under its preserved ID.
	waitCtx, waitCancel := context.WithTimeout(ctx, 15*time.Second)
	defer waitCancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	var settled *durable.SubmissionRecord
	for {
		rec, err := b.store.Submission(waitCtx, queuedID)
		if err != nil || rec == nil {
			t.Fatalf("queued submission disappeared: rec=%+v err=%v", rec, err)
		}
		settled = rec
		if rec.Status == durable.SubmissionDone && rec.Answer != nil {
			break
		}
		select {
		case <-waitCtx.Done():
			t.Fatalf("queued input did not finish after dependency recovery: rec=%+v err=%v", settled, waitCtx.Err())
		case <-tick.C:
		}
	}
	for range 2 {
		dedup := coreSubmit(t, b, ref, "queued", "queued work", "echo")
		if got := coreWait(t, dedup); dedup.ID != int64(queuedID) || got.Answer != "echo: queued work" {
			t.Fatalf("deduplicated queued outcome = id:%d %+v, want id:%d echo answer", dedup.ID, got, queuedID)
		}
	}
	if n := countContinues(); n != 1 {
		t.Fatalf("Continue submissions after repeated replays = %d, want exactly 1", n)
	}
}
