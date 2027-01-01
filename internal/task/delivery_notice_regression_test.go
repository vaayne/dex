package task_test

import (
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func TestUserDeliverySessionStaysLinkedAndTracksState(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, q, svc := openBoardTest(t)

	// Given an in_progress Task whose delivery Session has just been created.
	task, err := svc.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "assignee", Title: "Deliver feature", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !task.ResponsibleSessionID.Valid {
		t.Fatalf("expected responsible session for in_progress Task: %+v", task)
	}
	deliveryID := task.ResponsibleSessionID.Int64

	// Then ListTaskSessions immediately includes the primary delivery Session as running.
	sessions, err := q.ListTaskSessions(ctx, task.ID)
	if err != nil || len(sessions) != 1 || sessions[0].SessionID != deliveryID || sessions[0].State != "running" {
		t.Fatalf("initial ListTaskSessions = %+v, %v; want session %d running", sessions, err, deliveryID)
	}

	// When the delivery Session is stopped and fenced.
	handled, err := svc.StopDeliverySession(ctx, "assignee", deliveryID)
	if err != nil || !handled {
		t.Fatalf("StopDeliverySession = %v, %v; want true, nil", handled, err)
	}
	stopped, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.ResponsibleSessionID.Valid {
		t.Fatalf("expected responsible_session_id cleared after stop: %+v", stopped)
	}

	// Then ListTaskSessions still retains the delivery Session and no longer reports running.
	sessions, err = q.ListTaskSessions(ctx, task.ID)
	if err != nil || len(sessions) != 1 || sessions[0].SessionID != deliveryID || sessions[0].State != "cancelled" {
		t.Fatalf("stopped ListTaskSessions = %+v, %v; want session %d cancelled", sessions, err, deliveryID)
	}

	// And when a top-level delivery Session's latest turn finishes as done, ListTaskSessions reports completed.
	task2, err := svc.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "assignee", Title: "Finish feature", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	delivery2ID := task2.ResponsibleSessionID.Int64
	boardExec(t, conn, `UPDATE submissions SET status = 'done' WHERE session_id = ?`, delivery2ID)
	sessions2, err := q.ListTaskSessions(ctx, task2.ID)
	if err != nil || len(sessions2) != 1 || sessions2[0].SessionID != delivery2ID || sessions2[0].State != "completed" {
		t.Fatalf("completed ListTaskSessions = %+v, %v; want session %d completed", sessions2, err, delivery2ID)
	}
}

func TestUserSubmitForReviewWakesMainWithoutAutomaticOwnerOutbox(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, q, svc := openBoardTest(t)

	task, err := svc.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "assignee", Title: "Submit review wakes Main", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateTask(ctx, tasksvc.FormatKey(task.Number), tasksvc.UpdateParams{AssigneeBotID: new("other")}); err != nil {
		t.Fatal(err)
	}
	task = storedTask(t, q, task.ID)
	// An ordinary Event subscription does not hold delivery open.
	input, err := q.GetUnadmittedTaskWake(ctx, task.ResponsibleSessionID.Int64)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateMonitor(ctx, sqlc.CreateMonitorParams{ID: "subscription", OperationKey: "subscription", BotID: task.AssigneeBotID, SessionID: input.SessionID, RootRequestID: input.ID, SourceSubmissionID: input.ID, CheckEnv: "{}", MaxRuns: 1, DueAt: 9999, ExpiresAt: 9999, EventFilter: `{"eventType":"build","deadlineAt":9999}`}); err != nil {
		t.Fatal(err)
	}
	actor := scopedActor(ctx, t, q, task.ResponsibleSessionID.Int64)
	if err := commitLedger(ctx, t, conn, svc, func(q *sqlc.Queries, ledger *tasksvc.Ledger) error {
		cur, err := q.GetTask(ctx, task.ID)
		if err != nil {
			return err
		}
		_, err = ledger.TransitionStatus(ctx, actor, db.SourceTask, cur, tasksvc.StatusInReview, "Ready for review", time.Now().UnixMilli())
		return err
	}); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	var wakes int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE session_id = 1 AND source = 'wake' AND id LIKE ?`,
		tasksvc.AttentionWakePrefix(task.ID, task.Generation)+"review:%").Scan(&wakes); err != nil || wakes != 1 {
		t.Fatalf("Main review wakes = %d, %v; want 1", wakes, err)
	}
	if _, err := svc.UpdateTask(ctx, tasksvc.FormatKey(task.Number), tasksvc.UpdateParams{AssigneeBotID: new("assignee")}); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE status='pending' AND id LIKE ?`, tasksvc.AttentionWakePrefix(task.ID, task.Generation)+"review:%").Scan(&wakes); err != nil || wakes != 0 {
		t.Fatalf("superseded review wakes = %d, %v", wakes, err)
	}
	var outbox int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages`).Scan(&outbox); err != nil || outbox != 0 {
		t.Fatalf("outbox_messages count = %d, %v; want 0", outbox, err)
	}
}
