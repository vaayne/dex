package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/event"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserTaskDecisionRunsWhileMainIsBusy(t *testing.T) {
	t.Parallel()
	r := startNative(t, "bash")
	ctx := t.Context()
	started, release := filepath.Join(r.dir, "hold.started"), filepath.Join(r.dir, "hold.release")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	hold := fmt.Sprintf("touch '%s'; while [ ! -f '%s' ]; do sleep 0.05; done; echo hold", started, release)
	main, err := r.service.Post(ctx, "bot", MainKey, "", "busy-main", hold)
	if err != nil {
		t.Fatal(err)
	}
	waitFile(t, started)
	tsk, err := tasksvc.New(r.conn, nil).CreateTask(ctx, tasksvc.Owner, tasksvc.OriginUser, tasksvc.CreateTaskParams{AssigneeBotID: "bot", Title: "Independent decision", Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	chat := tsk.ResponsibleSessionID.Int64
	if chat == main {
		t.Fatal("delivery must be separate from Main")
	}
	if err := r.q.SetSessionSettings(ctx, sqlc.SetSessionSettingsParams{ID: chat, BotID: "bot", ModelProvider: "faux", ModelID: "echo", ThinkingLevel: "off"}); err != nil {
		t.Fatal(err)
	}
	wake, err := r.q.GetUnadmittedTaskWake(ctx, chat)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.service.reconcileSession(ctx, chat, ""); err != nil {
		t.Fatal(err)
	}
	if saved := awaitReceipt(t, r, wake.ID); saved.Status != "done" || !saved.AdmittedAt.Valid {
		t.Fatalf("the Task decision did not finish independently: %+v", saved)
	}
	if saved := receipt(t, r, "busy-main"); saved.Status != "pending" {
		t.Fatalf("Main stopped unexpectedly: %+v", saved)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = awaitReceipt(t, r, "busy-main")
}

func TestUserTaskWakeReplaysAdmissionAndKeepsLatePointers(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()

	tasks := tasksvc.New(r.conn, nil)
	events := event.New(r.conn, tasks)
	tsk, err := tasks.CreateTask(ctx, tasksvc.Owner, tasksvc.OriginUser, tasksvc.CreateTaskParams{AssigneeBotID: "bot", Title: "Stable decision scope", Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	object := tasksvc.Object{Type: "issue", Key: "scope"}
	if err := tasks.LinkObject(ctx, "bot", tsk.ID, "test", object); err != nil {
		t.Fatal(err)
	}
	create := func(i int) string {
		t.Helper()
		key := fmt.Sprintf("gate-%d", i)
		if err := tasks.AddWait(ctx, "bot", tsk.ID, tasksvc.Wait{Namespace: "test", Type: key, Object: object, AfterAt: 1, Alert: true}); err != nil {
			t.Fatal(err)
		}
		e, err := events.Accept(ctx, event.Event{Namespace: "test", ReceiptKey: key, Type: key, Objects: []event.Object{event.Object(object)}, Content: "untrusted body", OccurredAt: int64(i), ResolveWait: true})
		if err != nil || !e.Alerted {
			t.Fatalf("event %+v: %v", e, err)
		}
		return "source:" + e.EventID
	}
	conv, err := r.q.GetSession(ctx, tsk.ResponsibleSessionID.Int64)
	if err != nil {
		t.Fatal(err)
	}

	wake, err := r.q.GetUnadmittedTaskWake(ctx, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	options := engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}, ThinkingLevel: "off"}
	ref, err := r.service.execution(ctx, conv.ID, "bot", options)
	if err != nil {
		t.Fatal(err)
	}
	// The second event arrives after the first receipt read but before the native commit.
	secondCause := create(2)
	before, err := r.q.GetUnadmittedTaskWake(ctx, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	native, err := r.bots.Submit(ctx, ref, engine.Input{
		RequestID: wake.ID, Content: wake.Content, Kind: "task_wake", Origin: "web", Main: false, Options: options,
		RefreshContent: func(ctx context.Context) (string, error) { return r.service.snapshotTaskWake(ctx, wake.ID) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := native.Wait(ctx); err != nil || !strings.Contains(out.Answer, secondCause) || strings.Contains(out.Answer, "untrusted body") {
		t.Fatalf("native run did not see the refreshed wake: %+v, %v", out, err)
	}
	// A third event arrives after native admission but before the receipt update. Restart there.
	lateCause := create(3)
	latest, err := r.q.GetUnadmittedTaskWake(ctx, conv.ID)
	if err != nil || latest.ID != wake.ID || latest.Content == before.Content {
		t.Fatalf("late event did not update the unconfirmed wake: %+v, %v", latest, err)
	}
	r.close()
	reopened := openNativeTest(t, r.dir, "echo")
	if err := reopened.service.reconcileSession(ctx, conv.ID, ""); err != nil {
		t.Fatal(err)
	}
	if restored := awaitReceipt(t, reopened, wake.ID); !restored.AdmittedAt.Valid || restored.Content != before.Content {
		t.Fatalf("old wake must match its original native snapshot: %+v", restored)
	}
	next, err := reopened.q.GetUnadmittedTaskWake(ctx, conv.ID)
	if err != nil || next.ID == wake.ID || !strings.Contains(next.Content, lateCause) || strings.Contains(next.Content, secondCause) {
		t.Fatalf("pending wake after restart: %+v, %v; want fresh ID with latest pointers", next, err)
	}
	if err := reopened.service.reconcileSession(ctx, conv.ID, ""); err != nil {
		t.Fatal(err)
	}
	if second := awaitReceipt(t, reopened, next.ID); second.Status != "done" || !strings.Contains(second.Answer.String, lateCause) || strings.Contains(second.Answer.String, secondCause) {
		t.Fatalf("new wake did not deliver the late event: %+v", second)
	}
	var delivered int
	if err := reopened.conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE kind = 'task_wake' AND instr(content, ?) > 0`, lateCause).Scan(&delivered); err != nil || delivered != 1 {
		t.Fatalf("late fact was lost or repeated: %d, %v", delivered, err)
	}
}

func TestWithdrawnRecoveryDoesNotBlockCompetingResultSettlement(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	tasks := tasksvc.New(r.conn, nil)
	r.service.ConfigureTasks(tasks)
	task, err := tasks.CreateTask(ctx, tasksvc.Owner, tasksvc.OriginUser, tasksvc.CreateTaskParams{AssigneeBotID: "bot", Title: "Settle competing result", Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	chat := task.ResponsibleSessionID.Int64
	start, err := r.q.GetUnadmittedTaskWake(ctx, chat)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.service.settle(ctx, start.ID, engine.Outcome{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	recovery, err := r.q.GetUnadmittedTaskWake(ctx, chat)
	if err != nil || recovery.ID == start.ID {
		t.Fatalf("expected recovery after the initial decision: %+v, %v", recovery, err)
	}

	// A child result reaches delivery before the scheduled recovery is admitted.
	const result = "result:competing-worker"
	if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{ID: result, SessionID: chat, Content: "{}", Attachments: "null", Origin: "web", Producer: ProducerSubSession, Kind: "session_result"}); err != nil {
		t.Fatal(err)
	}
	if err := tasksvc.BindInput(ctx, r.q, result); err != nil {
		t.Fatal(err)
	}
	if _, err := r.service.snapshotTaskWake(ctx, recovery.ID); !errors.Is(err, errInputSettled) {
		t.Fatalf("expected redundant recovery to withdraw: %v", err)
	}
	if got := receipt(t, r, recovery.ID); got.Status != "unanswered" || got.Reason.String != "withdrawn" || got.AdmittedAt.Valid {
		t.Fatalf("redundant recovery ran: %+v", got)
	}

	if err := r.service.settle(ctx, result, engine.Outcome{Status: "done"}); err != nil {
		t.Fatalf("settle competing result: %v", err)
	}
	if got := receipt(t, r, result); got.Status != "done" {
		t.Fatalf("competing result was not settled: %+v", got)
	}
	assertWakeCounts(t, r, 2)
}

func assertWakeCounts(t *testing.T, r *nativeTest, want int) {
	t.Helper()
	var wakes, replies int
	if err := r.conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE kind = 'task_wake'`).Scan(&wakes); err != nil || wakes != want {
		t.Fatalf("wake count = %d, %v; want %d", wakes, err, want)
	}
	if err := r.conn.QueryRowContext(t.Context(), `SELECT count(*) FROM outbox_messages`).Scan(&replies); err != nil || replies != 0 {
		t.Fatalf("unexpected channel messages: %d, %v", replies, err)
	}
}

func TestUserScopedFollowUpBacksOffUntilActiveTurnSettles(t *testing.T) {
	t.Parallel()
	r := startNative(t, "bash")
	ctx := t.Context()
	tasks := tasksvc.New(r.conn, nil)
	task, err := tasks.CreateTask(ctx, tasksvc.Owner, tasksvc.OriginUser, tasksvc.CreateTaskParams{AssigneeBotID: "bot", Title: "Queue once", Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	conv, err := r.q.GetSession(ctx, task.ResponsibleSessionID.Int64)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := r.q.GetUnadmittedTaskWake(ctx, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.SettleSubmission(ctx, sqlc.SettleSubmissionParams{ID: initial.ID, Status: "done"}); err != nil {
		t.Fatal(err)
	}

	started, release := filepath.Join(r.dir, "followup.started"), filepath.Join(r.dir, "followup.release")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	finished := filepath.Join(r.dir, "followup.first-finished")
	hold := fmt.Sprintf("touch '%s'; while [ ! -f '%s' ]; do sleep 0.05; done; touch '%s'; echo first", started, release, finished)
	if _, err := r.service.Post(ctx, "bot", conv.ChannelKey, "", "first-task", hold); err != nil {
		t.Fatal(err)
	}
	waitFile(t, started)
	if _, err := r.service.Post(ctx, "bot", conv.ChannelKey, "", "followup-task", fmt.Sprintf("if [ -f '%s' ]; then echo next-after-first; else echo ran-too-early; fi", finished)); err != nil {
		t.Fatal(err)
	}
	if got := receipt(t, r, "followup-task"); got.Status != "pending" || got.AdmittedAt.Valid {
		t.Fatalf("busy follow-up must remain durable and unadmitted: %+v", got)
	}
	gate := r.service.sessionGate(conv.ID)
	r.service.coordinationMu.Lock()
	backingOff := gate.timer != nil
	r.service.coordinationMu.Unlock()
	if !backingOff {
		t.Fatal("busy follow-up left dispatch eligible for immediate retry")
	}

	runReconciler(t, r)
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	first := awaitReceipt(t, r, "first-task")
	next := awaitReceipt(t, r, "followup-task")
	if first.Status != "done" || next.Status != "done" || !strings.Contains(next.Answer.String, "next-after-first") {
		t.Fatalf("follow-up did not execute after the active turn: first=%+v next=%+v", first, next)
	}
}
