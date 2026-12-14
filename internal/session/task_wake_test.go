package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/event"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserTaskWakeFreezesAtAdmissionAndQueuesLatePointers(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()

	tasks := tasksvc.New(r.conn, nil)
	events := event.New(r.conn, tasks)
	tsk, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "bot", Title: "Stable decision scope", Status: tasksvc.StatusInProgress})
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
	ref, err := r.service.createExecution(ctx, conv.ID, "bot", options)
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
		RequestID: wake.ID, Content: wake.Content, Kind: "task_wake", Origin: db.SourceTask, Options: options,
		RefreshContent: func(ctx context.Context) (string, error) { return r.service.freezeTaskWake(ctx, wake.ID) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := native.Wait(ctx); err != nil || !strings.Contains(out.Answer, secondCause) || strings.Contains(out.Answer, "untrusted body") {
		t.Fatalf("native run did not see the refreshed wake: %+v, %v", out, err)
	}
	// Admission froze the wake. A third event then queues a new wake. Restart there.
	frozen, err := r.q.GetSubmission(ctx, wake.ID)
	if err != nil || !frozen.AdmittedAt.Valid || frozen.Content != before.Content {
		t.Fatalf("admission did not freeze the wake: %+v, %v", frozen, err)
	}
	lateCause := create(3)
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
	if err := reopened.conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE source = 'task' AND instr(content, ?) > 0`, lateCause).Scan(&delivered); err != nil || delivered != 1 {
		t.Fatalf("late fact was lost or repeated: %d, %v", delivered, err)
	}
}

func TestUserTaskFollowUpRunsAfterActiveTurnSettles(t *testing.T) {
	t.Parallel()
	r := startNative(t, "bash")
	ctx := t.Context()
	tasks := tasksvc.New(r.conn, nil)
	task, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "bot", Title: "Queue once", Status: tasksvc.StatusInProgress})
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
	if _, err := r.service.Send(ctx, "bot", conv.ChannelKey, Message{ID: "first-task", Content: hold}); err != nil {
		t.Fatal(err)
	}
	waitFile(t, started)
	if _, err := r.service.Send(ctx, "bot", conv.ChannelKey, Message{ID: "followup-task", Content: fmt.Sprintf("if [ -f '%s' ]; then echo next-after-first; else echo ran-too-early; fi", finished)}); err != nil {
		t.Fatal(err)
	}
	if got := receipt(t, r, "followup-task"); got.Status != "pending" || got.AdmittedAt.Valid {
		t.Fatalf("busy follow-up must remain durable and unadmitted: %+v", got)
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
