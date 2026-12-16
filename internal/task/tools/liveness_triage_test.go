package tools

import (
	"errors"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserOwnerOriginAndMainWakeControlCloseAndCancel(t *testing.T) {
	t.Parallel()
	// Given channel policies where telegram:owner and web are authorized user origins, while telegram:guest is not.
	s, conn := openTools(t)
	s.ConfigureChannelOrigins(func(origin string) bool { return origin == "web" || origin == "telegram:owner" })
	ctx := t.Context()
	if _, err := conn.ExecContext(ctx, `INSERT INTO submissions (id, session_id, content, status, created_at, source, origin) VALUES
		('guest-turn', 1, 'guest', 'pending', 1, 'user', 'telegram:guest'),
		('owner-tg-turn', 1, 'owner', 'pending', 1, 'user', 'telegram:owner'),
		('monitor:close-check', 1, 'wake', 'pending', 1, 'wake', '')`); err != nil {
		t.Fatal(err)
	}
	t1, err := s.New(ctx, toolCall("assignee", 1, "user", "held-cancel"), TaskNewArgs{Title: "Held cancel", Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := s.New(ctx, toolCall("assignee", 1, "user", "held-close"), TaskNewArgs{Title: "Held close", Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}

	// Non-Owner channel user is refused.
	if _, err := s.Update(ctx, toolCall("assignee", 1, "guest-turn", "guest-cancel"), TaskUpdateArgs{ID: t1.Key, Status: tasksvc.StatusCancelled}); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("guest cancel task: got %v, want ErrForbidden", err)
	}
	if _, err := s.Update(ctx, toolCall("assignee", 1, "guest-turn", "guest-done"), TaskUpdateArgs{ID: t2.Key, Status: tasksvc.StatusDone, Result: "done"}); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("guest close task: got %v, want ErrForbidden", err)
	}

	// Owner channel turn can cancel, and Main on a wake turn can mark done.
	if cancelled, err := s.Update(ctx, toolCall("assignee", 1, "owner-tg-turn", "owner-tg-cancel"), TaskUpdateArgs{ID: t1.Key, Status: tasksvc.StatusCancelled}); err != nil || cancelled.Status != tasksvc.StatusCancelled {
		t.Fatalf("owner channel cancel: %+v, %v", cancelled, err)
	}
	if closed, err := s.Update(ctx, toolCall("assignee", 1, "monitor:close-check", "wake-done"), TaskUpdateArgs{ID: t2.Key, Status: tasksvc.StatusDone, Result: "Verified by Main"}); err != nil || closed.Status != tasksvc.StatusDone {
		t.Fatalf("Main wake close: %+v, %v", closed, err)
	}
}

func TestUserMainCloseFencesActiveWorkAndTwoHourStallWakesMain(t *testing.T) {
	t.Parallel()
	s, conn := openTools(t)
	ctx := t.Context()
	q := sqlc.New(conn)

	// Part 1: Main closing active work fences old delivery and emits no outbox notice.
	active, err := s.New(ctx, toolCall("assignee", 1, "user", "active-close"), TaskNewArgs{
		Title: "Active delivery", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	before, err := q.GetTask(ctx, active.ID)
	if err != nil {
		t.Fatal(err)
	}
	oldSession := before.ResponsibleSessionID.Int64
	if _, err := s.Update(ctx, toolCall("assignee", 1, "user", "owner-close-active"), TaskUpdateArgs{
		ID: active.Key, Status: tasksvc.StatusDone, Result: "Owner confirmed completion",
	}); err != nil {
		t.Fatalf("Main close on active work failed: %v", err)
	}
	after, err := q.GetTask(ctx, active.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != tasksvc.StatusDone || after.Generation != before.Generation+1 || after.ResponsibleSessionID.Valid || after.AcceptanceResult != "Owner confirmed completion" {
		t.Fatalf("unexpected closed active Task: %+v", after)
	}
	var abortPending int64
	if err := conn.QueryRowContext(ctx, `SELECT abort_pending FROM sessions WHERE id = ?`, oldSession).Scan(&abortPending); err != nil || abortPending != 1 {
		t.Fatalf("old delivery Session was not retired: abort_pending=%d, %v", abortPending, err)
	}
	var notices int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages`).Scan(&notices); err != nil || notices != 0 {
		t.Fatalf("Close should not emit outbox notice: %d, %v", notices, err)
	}

	// Part 2: Main closing in_review reuses existing acceptance_result when result is omitted.
	inReview, err := s.New(ctx, toolCall("assignee", 1, "user", "review-close"), TaskNewArgs{
		Title: "Reviewed work", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	revRow, err := q.GetTask(ctx, inReview.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, scopedToolCall(ctx, t, conn, revRow, "submit-review"), TaskUpdateArgs{
		ID: inReview.Key, Status: tasksvc.StatusInReview, Result: "PR checks passed",
	}); err != nil {
		t.Fatalf("submit in_review failed: %v", err)
	}
	if closed, err := s.Update(ctx, toolCall("assignee", 1, "user", "owner-close-review"), TaskUpdateArgs{
		ID: inReview.Key, Status: tasksvc.StatusDone,
	}); err != nil || closed.Status != tasksvc.StatusDone || closed.AcceptanceResult != "PR checks passed" {
		t.Fatalf("Main close on in_review did not reuse acceptance result: %+v, %v", closed, err)
	}

	// Part 3: stalled triggers after 2h without progress (last_milestone_at) when live work exists.
	stalled, err := s.New(ctx, toolCall("assignee", 1, "user", "exec-stall"), TaskNewArgs{
		Title: "Long execution", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	stallRow, err := q.GetTask(ctx, stalled.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(3 * time.Hour)
	twoHoursAgo := now.Add(-2 * time.Hour).UnixMilli()
	oneHourAgo := now.Add(-1 * time.Hour).UnixMilli()
	if _, err := conn.ExecContext(ctx, `UPDATE submissions SET admitted_at = ? WHERE session_id = ?`, twoHoursAgo, stallRow.ResponsibleSessionID.Int64); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE tasks SET last_milestone_at = ?, next_check_at = ? WHERE id = ?`, oneHourAgo, now.UnixMilli(), stallRow.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.ReconcileDue(ctx, now); err != nil {
		t.Fatal(err)
	}
	check1, err := q.GetTask(ctx, stallRow.ID)
	if err != nil || check1.AttentionReason != "" {
		t.Fatalf("recent progress (<2h) should not trigger stalled, got %+v, %v", check1, err)
	}

	if _, err := conn.ExecContext(ctx, `UPDATE tasks SET last_milestone_at = ?, next_check_at = ? WHERE id = ?`, twoHoursAgo, now.UnixMilli(), stallRow.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.ReconcileDue(ctx, now); err != nil {
		t.Fatal(err)
	}
	check2, err := q.GetTask(ctx, stallRow.ID)
	if err != nil || check2.AttentionReason != "stalled" {
		t.Fatalf("progress >=2h with live work should trigger stalled, got %+v, %v", check2, err)
	}
	var wakes int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE session_id = 1 AND source = 'wake' AND id LIKE ?`,
		tasksvc.AttentionWakePrefix(stallRow.ID, stallRow.Generation)+"stalled:%").Scan(&wakes); err != nil || wakes != 1 {
		t.Fatalf("stalled Main wakes = %d, %v; want 1", wakes, err)
	}
}

func TestUserDeliverySessionCannotSetDoneEvenOnUserTurn(t *testing.T) {
	t.Parallel()
	s, conn := openTools(t)
	ctx := t.Context()

	row, err := s.tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "assignee", Title: "Delivery cannot close", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	sid := row.ResponsibleSessionID.Int64
	execID := 300 + sid
	if _, err := conn.ExecContext(ctx, `UPDATE sessions SET execution_id = ? WHERE id = ?`, execID, sid); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO submissions (id, session_id, content, status, created_at, origin, source) VALUES ('delivery-user-turn', ?, 'close it', 'pending', 10, 'web', 'user')`, sid); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO task_inputs (submission_id, task_id, generation) VALUES ('delivery-user-turn', ?, ?)`, row.ID, row.Generation); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, toolCall("assignee", execID, "delivery-user-turn", "user-close-in-delivery"), TaskUpdateArgs{
		ID: tasksvc.FormatKey(row.Number), Status: tasksvc.StatusDone, Result: "Cannot close from delivery",
	}); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("delivery Session set done on user turn = %v; want ErrForbidden", err)
	}
}
