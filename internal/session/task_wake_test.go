package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/event"
	tasksvc "github.com/vaayne/dex/internal/task"
	"github.com/vaayne/dex/internal/upload"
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
	if n, err := r.q.LinkTaskObject(ctx, sqlc.LinkTaskObjectParams{BotID: "bot", TaskID: tsk.ID, Namespace: "source:test", ObjectType: object.Type, ObjectKey: object.Key}); err != nil || n != 1 {
		t.Fatalf("link object: %d, %v", n, err)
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
	create := func(i int) string {
		t.Helper()
		key := fmt.Sprintf("gate-%d", i)
		now := r.service.now()
		info, err := r.service.ToolMonitorSet(ctx, engine.TaskContext{
			BotID: "bot", ConversationID: ref.ID, SourceRequestID: wake.ID, Key: "op-" + key,
		}, MonitorSetArgs{Event: &EventMonitorArgs{
			Namespace: "source:test", ObjectType: object.Type, ObjectKey: object.Key, EventType: key, Revision: "r1",
			DeadlineAt: now.Add(time.Hour).UnixMilli(),
		}})
		if err != nil {
			t.Fatalf("create monitor %s: %v", key, err)
		}
		if _, err := events.Accept(ctx, event.Event{
			SubscriptionID: "test", BotID: "bot", ReceiptKey: key, ChangeKey: key, Type: key, Objects: []event.Object{event.Object(object)},
			Revision: "r1", Summary: "untrusted body", OccurredAt: now.UnixMilli(), TrustedMonitor: true,
		}); err != nil {
			t.Fatalf("event %s: %v", key, err)
		}
		if err := r.service.FireDueMonitors(ctx); err != nil {
			t.Fatalf("fire monitors %s: %v", key, err)
		}
		return "monitor:" + strings.TrimPrefix(info.ID, "schedule-") + ":1"
	}
	// The second event arrives after the first receipt read but before the native commit.
	secondCause := create(2)
	before, err := r.q.GetUnadmittedTaskWake(ctx, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	native, err := r.bots.Submit(ctx, ref, engine.Input{
		RequestID: wake.ID, Content: wake.Content, Kind: "task_wake", Origin: db.SourceTask, Options: options,
		RefreshContent: func(ctx context.Context) (string, error) { return r.service.freezeTaskWake(ctx, wake.ID, nil) },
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
	next, err := r.q.GetUnadmittedTaskWake(ctx, conv.ID)
	if err != nil || next.ID == wake.ID || !strings.Contains(next.Content, lateCause) || strings.Contains(next.Content, secondCause) {
		t.Fatalf("pending wake before restart: %+v, %v; want fresh ID with latest pointers", next, err)
	}
	r.close()
	reopened := openNativeTest(t, r.dir, "echo")
	if err := reopened.service.reconcileSession(ctx, conv.ID, ""); err != nil {
		t.Fatal(err)
	}
	if restored := awaitReceipt(t, reopened, wake.ID); !restored.AdmittedAt.Valid || restored.Content != before.Content {
		t.Fatalf("old wake must match its original native snapshot: %+v", restored)
	}
	if second := awaitReceipt(t, reopened, next.ID); second.Status != "done" || !strings.Contains(second.Answer.String, lateCause) || strings.Contains(second.Answer.String, secondCause) {
		t.Fatalf("new wake did not deliver the late event: %+v", second)
	}
	var delivered int
	if err := reopened.conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE source = 'task' AND instr(content, ?) > 0`, lateCause).Scan(&delivered); err != nil || delivered != 1 {
		t.Fatalf("late fact was lost or repeated: %d, %v", delivered, err)
	}
}

func TestUserTaskWakeRetriesWhenFeedbackAddsFilesDuringAdmission(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	tasks := tasksvc.New(r.conn, nil)
	task, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "bot", Title: "Late file", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := task.ResponsibleSessionID.Int64
	wake, err := r.q.GetUnadmittedTaskWake(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	options := engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}, ThinkingLevel: "off"}
	ref, err := r.service.createExecution(ctx, sessionID, "bot", options)
	if err != nil {
		t.Fatal(err)
	}
	file, err := upload.New(filepath.Join(r.dir, "agents", "bot")).Save("late.txt", strings.NewReader("late feedback"))
	if err != nil {
		t.Fatal(err)
	}

	// The initial wake has no files. The Owner posts feedback while the Runner
	// is preparing that wake, before the admission writer takes its snapshot.
	_, err = r.bots.Submit(ctx, ref, engine.Input{
		RequestID: wake.ID, Content: wake.Content, Kind: "task_wake", Options: options,
		ValidateAdmission: func(ctx context.Context, _ engine.Ref) error {
			_, err := tasks.PostEntry(ctx, tasksvc.Owner, db.SourceUser, task.ID, tasksvc.PostEntryParams{
				Content:         "Read this feedback",
				AttachmentBotID: "bot", Attachments: []engine.Attachment{file},
			}, nil)
			return err
		},
		RefreshContent: func(ctx context.Context) (string, error) {
			return r.service.freezeTaskWake(ctx, wake.ID, nil)
		},
	})
	if !errors.Is(err, errTaskWakeFilesChanged) {
		t.Fatalf("admission with the old file list returned %v", err)
	}
	if pending := receipt(t, r, wake.ID); pending.AdmittedAt.Valid || pending.Status != "pending" {
		t.Fatalf("the original request must stay pending: %+v", pending)
	}

	if err := r.service.reconcileSession(ctx, sessionID, ""); err != nil {
		t.Fatal(err)
	}
	done := awaitReceipt(t, r, wake.ID)
	if done.Status != "done" || !strings.Contains(done.Answer.String, "Read this feedback") ||
		!strings.Contains(done.Answer.String, filepath.Join(r.dir, "agents", "bot", "workspace", file.Path)) {
		t.Fatalf("the same wake must deliver the new content and file: %+v", done)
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

func TestUserSessionDetailsAndListExposeActiveAndHistoricalTaskLink(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()

	tasks := tasksvc.New(r.conn, nil)
	tsk, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "bot", Title: "Bidirectional link", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	wantKey := tasksvc.FormatKey(tsk.Number)
	sid := tsk.ResponsibleSessionID.Int64

	// While active, Get and List expose TaskKey and TaskTitle.
	got, err := r.service.Get(ctx, "bot", sid)
	if err != nil || got.TaskKey != wantKey || got.TaskTitle != "Bidirectional link" {
		t.Fatalf("active Get = %+v, %v; want %s", got, err, wantKey)
	}
	listed, err := r.service.List(ctx, "bot")
	if err != nil || len(listed) == 0 || listed[0].TaskKey != wantKey || listed[0].TaskTitle != "Bidirectional link" {
		t.Fatalf("active List = %+v, %v; want %s", listed, err, wantKey)
	}

	// After closing the Task (clearing responsible_session_id), task_sessions fallback still exposes TaskKey and TaskTitle.
	if _, err := tasks.UpdateTask(ctx, tsk.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusDone)}); err != nil {
		t.Fatal(err)
	}
	gotAfter, err := r.service.Get(ctx, "bot", sid)
	if err != nil || gotAfter.TaskKey != wantKey || gotAfter.TaskTitle != "Bidirectional link" {
		t.Fatalf("closed Get = %+v, %v; want %s", gotAfter, err, wantKey)
	}
}

func TestUserMainCannotScheduleWaitCommandsOrManageAnotherBot(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	tasks := tasksvc.New(r.conn, nil)
	_, call := taskParent(t, r)
	warmOtherBot(t, r)
	for _, bot := range []string{"bot", "other"} {
		// Given deliveries under two Bots.
		delivery, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: bot, Title: "Dependency", Status: tasksvc.StatusInProgress})
		if err != nil {
			t.Fatal(err)
		}
		// When Main supplies a command or names a different assignee.
		a := MonitorSetArgs{Wait: true, Prompt: "Build", TaskID: delivery.ID}
		if bot == "bot" {
			a.Command = "printf ready"
		}
		// Then neither request registers a Monitor.
		if _, err := r.service.ToolMonitorSet(ctx, call, a); !errors.Is(err, tasksvc.ErrForbidden) {
			t.Fatalf("Main wait for %s: %v", bot, err)
		}
	}
}

func TestUserLateWaitFailureCannotReplaceSuccess(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	tasks := tasksvc.New(r.conn, nil)
	delivery, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "bot", Title: "Build", Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	sid := delivery.ResponsibleSessionID.Int64
	wake, err := r.q.GetUnadmittedTaskWake(ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := r.service.createExecution(ctx, sid, "bot", engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}, ThinkingLevel: "off"})
	if err != nil {
		t.Fatal(err)
	}
	// Given a check that has saved its baseline.
	info, err := r.service.ToolMonitorSet(ctx, engine.TaskContext{BotID: "bot", ConversationID: ref.ID, SourceRequestID: wake.ID, Key: "check-build"}, MonitorSetArgs{Wait: true, Command: "printf pending", Prompt: "Build"})
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimPrefix(info.ID, "schedule-")
	claim, _, err := r.service.claimMonitor(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.service.finishMonitor(ctx, claim, monitorResult{hash: "baseline"}); err != nil {
		t.Fatal(err)
	}
	// When a late failure arrives for the settled attempt.
	if err := r.service.finishMonitor(ctx, claim, monitorResult{err: context.DeadlineExceeded}); err != nil {
		t.Fatal(err)
	}
	// Then it cannot disable the next check or replace the baseline.
	row, err := r.q.GetMonitor(ctx, id)
	if err != nil || row.Outcome != "baseline recorded" || row.IntervalSeconds != 86400 || row.OutputHash != "baseline" {
		t.Fatalf("late failure changed check: %+v, %v", row, err)
	}
}
