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

func TestUserQueuedWorkDoesNotSpamDelayAndEscalatesToMainWhenStalled(t *testing.T) {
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
	// Before 20 minutes of queue wait (by forcing an early due check), live work defers quietly with no delay notice.
	early := time.UnixMilli(row.NextCheckAt.Int64).Add(-5 * time.Minute)
	if _, err := conn.ExecContext(ctx, `UPDATE tasks SET next_check_at = ? WHERE id = ?`, early.UnixMilli(), task.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.ReconcileDue(ctx, early); err != nil {
		t.Fatal(err)
	}
	var notices, mainWakes int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel = 'web' AND source_submission_id = 'user'`).Scan(&notices); err != nil || notices != 0 {
		t.Fatalf("expected no delay notification while queued under 20m: %d, %v", notices, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE session_id = 1 AND source = 'wake' AND id LIKE 'task-attention:%'`).Scan(&mainWakes); err != nil || mainWakes != 0 {
		t.Fatalf("expected no Main wake before 20m stall: %d, %v", mainWakes, err)
	}

	// At >= 20 minutes queued without admission, reconcile escalates as queued_stalled and wakes Main (not user directly).
	stalledAt := time.UnixMilli(row.NextCheckAt.Int64).Add(time.Minute)
	if _, err := conn.ExecContext(ctx, `UPDATE tasks SET next_check_at = ? WHERE id = ?`, stalledAt.UnixMilli(), task.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.ReconcileDue(ctx, stalledAt); err != nil {
		t.Fatal(err)
	}
	after, err := q.GetTask(ctx, task.ID)
	if err != nil || after.AttentionReason != "queued_stalled" {
		t.Fatalf("expected queued_stalled attention, got %+v, %v", after, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE session_id = 1 AND source = 'wake' AND id LIKE ?`, tasksvc.AttentionWakePrefix(task.ID, after.Generation)+"%").Scan(&mainWakes); err != nil || mainWakes != 1 {
		t.Fatalf("expected one Main attention wake: %d, %v", mainWakes, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel = 'web' AND source_submission_id = 'user'`).Scan(&notices); err != nil || notices != 0 {
		t.Fatalf("first attention should route to Main before notifying user: %d, %v", notices, err)
	}
	var input int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE session_id = ?`, row.ResponsibleSessionID.Int64).Scan(&input); err != nil || input != 1 {
		t.Fatalf("queued delivery polled the model or duplicated an input: %d, %v", input, err)
	}
}

func TestUserDueTaskFailureDoesNotRollBackOtherNotices(t *testing.T) {
	t.Parallel()
	// Given two stalled deliveries whose single Main attention resume has already been used.
	s, conn := openTools(t)
	ctx := t.Context()
	q := sqlc.New(conn)
	firstStall := time.Now().Add(time.Hour)
	created := make([]TaskInfo, 0, 2)
	for _, name := range []string{"broken", "ready"} {
		info, err := s.New(ctx, toolCall("assignee", 1, "user", name), TaskNewArgs{Title: name, Status: tasksvc.StatusInProgress})
		if err != nil {
			t.Fatal(err)
		}
		created = append(created, info)
	}
	if err := s.tasks.ReconcileDue(ctx, firstStall); err != nil {
		t.Fatal(err)
	}
	for _, info := range created {
		row, err := q.GetTask(ctx, info.ID)
		if err != nil {
			t.Fatal(err)
		}
		var wakeID string
		if err := conn.QueryRowContext(ctx, `SELECT id FROM submissions WHERE session_id = 1 AND source = 'wake' AND id LIKE ?`,
			tasksvc.AttentionWakePrefix(row.ID, row.Generation)+"%").Scan(&wakeID); err != nil {
			t.Fatalf("missing Main attention wake for %s: %v", info.Title, err)
		}
		if _, err := s.Update(ctx, toolCall("assignee", 1, wakeID, "resume-"+info.Title), TaskUpdateArgs{ID: info.Key, Action: "resume"}); err != nil {
			t.Fatalf("resume %s: %v", info.Title, err)
		}
	}
	now := time.Now().Add(2 * time.Hour)
	if _, err := conn.ExecContext(ctx, `CREATE TRIGGER fail_one BEFORE INSERT ON task_entries WHEN (SELECT title FROM tasks WHERE id=NEW.task_id)='broken' BEGIN SELECT RAISE(ABORT,'fixture failure'); END`); err != nil {
		t.Fatal(err)
	}
	// When one Task cannot commit its attention fact, the other still notifies the Owner.
	if err := s.tasks.ReconcileDue(ctx, now); err == nil {
		t.Fatal("missing Task failure")
	}
	var notices int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel = 'web' AND body LIKE '%queued for at least 20 minutes%'`).Scan(&notices); err != nil || notices != 1 {
		t.Fatalf("notices=%d, err=%v", notices, err)
	}
	// The failed Task retries alone.
	if _, err := conn.ExecContext(ctx, `DROP TRIGGER fail_one`); err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.ReconcileDue(ctx, now); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel = 'web' AND body LIKE '%queued for at least 20 minutes%'`).Scan(&notices); err != nil || notices != 2 {
		t.Fatalf("notices=%d, err=%v", notices, err)
	}
}
