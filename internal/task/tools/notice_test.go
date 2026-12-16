package tools

import (
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserTaskReviewAndMainWakeRollBackAndReplayTogether(t *testing.T) {
	t.Parallel()
	s, conn := openTools(t)
	ctx := t.Context()
	q := sqlc.New(conn)
	task, err := s.New(ctx, toolCall("assignee", 1, "user", "new-for-review"), TaskNewArgs{
		Title: "Deliver the result", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	before, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	c := scopedToolCall(t.Context(), t, conn, before, "acceptance-evidence")
	_, err = s.Post(ctx, c, TaskPostArgs{ID: task.ID, Content: "Inspected the artifact"})
	if err != nil {
		t.Fatal(err)
	}
	before, err = q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	c.Key += "/in_review"
	a := TaskUpdateArgs{ID: task.ID, Status: tasksvc.StatusInReview, Result: "Actual result met the criteria"}
	if _, err := conn.ExecContext(ctx, `CREATE TRIGGER fail_wake BEFORE INSERT ON submissions WHEN NEW.source = 'wake' BEGIN SELECT RAISE(ABORT, 'fixture wake failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, c, a); err == nil {
		t.Fatal("in_review committed without its Main wake")
	}
	if after, err := q.GetTask(ctx, task.ID); err != nil || after != before {
		t.Fatalf("failed wake changed the Task: %+v, %v", after, err)
	}
	if _, err := conn.ExecContext(ctx, `DROP TRIGGER fail_wake`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if reviewed, err := s.Update(ctx, c, a); err != nil || reviewed.Status != tasksvc.StatusInReview {
			t.Fatalf("retry returned %+v, %v", reviewed, err)
		}
	}
	var wakes int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE session_id = 1 AND source = 'wake' AND id LIKE ?`,
		tasksvc.AttentionWakePrefix(task.ID, before.Generation)+"review:%").Scan(&wakes); err != nil || wakes != 1 {
		t.Fatalf("want one Main review wake: count=%d, %v", wakes, err)
	}
}

func TestUserLiveWorkDoesNotWakeMainBeforeTwoHourStall(t *testing.T) {
	t.Parallel()
	s, conn := openTools(t)
	ctx := t.Context()
	task, err := s.New(ctx, toolCall("assignee", 1, "user", "queued-task"), TaskNewArgs{Title: "Await Runner", Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)
	row, err := q.GetTask(ctx, task.ID)
	if err != nil || !row.NextCheckAt.Valid {
		t.Fatalf("Task missing its deadline: %+v, %v", row, err)
	}
	// Before 2 hours without progress, live work defers quietly with no Main wake and no outbox notice.
	early := time.UnixMilli(row.LastMilestoneAt).Add(90 * time.Minute)
	if _, err := conn.ExecContext(ctx, `UPDATE tasks SET next_check_at = ? WHERE id = ?`, early.UnixMilli(), task.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.ReconcileDue(ctx, early); err != nil {
		t.Fatal(err)
	}
	var notices, mainWakes int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages`).Scan(&notices); err != nil || notices != 0 {
		t.Fatalf("expected no outbox notification: %d, %v", notices, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE session_id = 1 AND source = 'wake' AND id LIKE 'task-attention:%'`).Scan(&mainWakes); err != nil || mainWakes != 0 {
		t.Fatalf("expected no Main wake before 2h stall: %d, %v", mainWakes, err)
	}

	// At >= 2 hours without progress, reconcile marks stalled and wakes Main once (no outbox).
	stalledAt := time.UnixMilli(row.LastMilestoneAt).Add(2 * time.Hour)
	if _, err := conn.ExecContext(ctx, `UPDATE tasks SET next_check_at = ? WHERE id = ?`, stalledAt.UnixMilli(), task.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.ReconcileDue(ctx, stalledAt); err != nil {
		t.Fatal(err)
	}
	after, err := q.GetTask(ctx, task.ID)
	if err != nil || after.AttentionReason != "stalled" {
		t.Fatalf("expected stalled attention, got %+v, %v", after, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE session_id = 1 AND source = 'wake' AND id LIKE ?`, tasksvc.AttentionWakePrefix(task.ID, after.Generation)+"stalled:%").Scan(&mainWakes); err != nil || mainWakes != 1 {
		t.Fatalf("expected one Main attention wake: %d, %v", mainWakes, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages`).Scan(&notices); err != nil || notices != 0 {
		t.Fatalf("expected zero outbox notices: %d, %v", notices, err)
	}
	var input int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE session_id = ?`, row.ResponsibleSessionID.Int64).Scan(&input); err != nil || input != 1 {
		t.Fatalf("queued delivery polled the model or duplicated an input: %d, %v", input, err)
	}
}

func TestUserDueTaskFailureDoesNotRollBackOtherMainWakes(t *testing.T) {
	t.Parallel()
	s, conn := openTools(t)
	ctx := t.Context()
	for _, name := range []string{"broken", "ready"} {
		if _, err := s.New(ctx, toolCall("assignee", 1, "user", name), TaskNewArgs{Title: name, Status: tasksvc.StatusInProgress}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Add(3 * time.Hour)
	if _, err := conn.ExecContext(ctx, `CREATE TRIGGER fail_one BEFORE INSERT ON task_entries WHEN (SELECT title FROM tasks WHERE id=NEW.task_id)='broken' BEGIN SELECT RAISE(ABORT,'fixture failure'); END`); err != nil {
		t.Fatal(err)
	}
	// When one Task cannot commit its attention fact, the other still wakes Main.
	if err := s.tasks.ReconcileDue(ctx, now); err == nil {
		t.Fatal("missing Task failure")
	}
	var wakes int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE session_id = 1 AND source = 'wake' AND id LIKE 'task-attention:%'`).Scan(&wakes); err != nil || wakes != 1 {
		t.Fatalf("wakes=%d, err=%v; want 1", wakes, err)
	}
	// The failed Task retries alone.
	if _, err := conn.ExecContext(ctx, `DROP TRIGGER fail_one`); err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.ReconcileDue(ctx, now); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE session_id = 1 AND source = 'wake' AND id LIKE 'task-attention:%'`).Scan(&wakes); err != nil || wakes != 2 {
		t.Fatalf("wakes=%d, err=%v; want 2", wakes, err)
	}
}
