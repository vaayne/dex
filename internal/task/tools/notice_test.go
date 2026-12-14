package tools

import (
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserTaskAcceptanceAndNoticeRollBackAndReplayTogether(t *testing.T) {
	t.Parallel()
	s, conn := openTools(t)
	ctx := t.Context()
	q := sqlc.New(conn)
	task, err := s.New(ctx, toolCall("assignee", 1, "user", "new-for-notice"), TaskNewArgs{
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
	c.Key += "/accepted"
	a := TaskUpdateArgs{ID: task.ID, Status: "done", Result: "Actual result met the criteria"}
	if _, err := conn.ExecContext(ctx, `CREATE TRIGGER fail_notice BEFORE INSERT ON outbox_messages WHEN NEW.channel = 'web' BEGIN SELECT RAISE(ABORT, 'fixture notice failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, c, a); err == nil {
		t.Fatal("acceptance committed without its notice")
	}
	if after, err := q.GetTask(ctx, task.ID); err != nil || after != before {
		t.Fatalf("failed notification changed the Task: %+v, %v", after, err)
	}
	if _, err := conn.ExecContext(ctx, `DROP TRIGGER fail_notice`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if done, err := s.Update(ctx, c, a); err != nil || done.Status != "done" {
			t.Fatalf("retry returned %+v, %v", done, err)
		}
	}
	var notices int
	var sessionID int64
	if err := conn.QueryRowContext(ctx, `SELECT count(*), max(session_id) FROM outbox_messages WHERE channel = 'web' AND source_submission_id = 'user'`).Scan(&notices, &sessionID); err != nil || notices != 1 || sessionID != 1 {
		t.Fatalf("want one notice on the original Owner route: count=%d Session=%d, %v", notices, sessionID, err)
	}
}

func TestUserGetsOneDelayNoticeWhileDeliveryIsQueued(t *testing.T) {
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
	first := time.UnixMilli(row.NextCheckAt.Int64)
	for _, elapsed := range []time.Duration{0, 20 * time.Minute, time.Hour} {
		if err := s.tasks.ReconcileDue(ctx, first.Add(elapsed)); err != nil {
			t.Fatal(err)
		}
	}
	var notices, input int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel = 'web' AND source_submission_id = 'user' AND body LIKE '%No verified change in 20 minutes%'`).Scan(&notices); err != nil || notices != 1 {
		t.Fatalf("expected one factual delay notification: %d, %v", notices, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE session_id = ?`, row.ResponsibleSessionID.Int64).Scan(&input); err != nil || input != 1 {
		t.Fatalf("queued delivery polled the model or duplicated an input: %d, %v", input, err)
	}
}

func TestUserDueTaskFailureDoesNotRollBackOtherNotices(t *testing.T) {
	t.Parallel()
	// Given two queued deliveries at the same deadline.
	s, conn := openTools(t)
	ctx := t.Context()
	for _, name := range []string{"broken", "ready"} {
		if _, err := s.New(ctx, toolCall("assignee", 1, "user", name), TaskNewArgs{Title: name, Status: tasksvc.StatusInProgress}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Add(time.Hour)
	if _, err := conn.ExecContext(ctx, `CREATE TRIGGER fail_one BEFORE INSERT ON task_entries WHEN (SELECT title FROM tasks WHERE id=NEW.task_id)='broken' BEGIN SELECT RAISE(ABORT,'fixture failure'); END`); err != nil {
		t.Fatal(err)
	}
	// When one Task cannot commit its fact, the other still notifies the Owner.
	if err := s.tasks.ReconcileDue(ctx, now); err == nil {
		t.Fatal("missing Task failure")
	}
	var notices int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel = 'web' AND body LIKE '%No verified change%'`).Scan(&notices); err != nil || notices != 1 {
		t.Fatalf("notices=%d, err=%v", notices, err)
	}
	// The failed Task retries alone.
	if _, err := conn.ExecContext(ctx, `DROP TRIGGER fail_one`); err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.ReconcileDue(ctx, now); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel = 'web' AND body LIKE '%No verified change%'`).Scan(&notices); err != nil || notices != 2 {
		t.Fatalf("notices=%d, err=%v", notices, err)
	}
}
