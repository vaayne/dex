package tools

import (
	"errors"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserMainAttentionResumeRequiresBoundWakeAndConsumesBudget(t *testing.T) {
	t.Parallel()
	// Given a stalled Task in needs_attention with a bound Main attention wake.
	s, conn := openTools(t)
	ctx := t.Context()
	q := sqlc.New(conn)

	info, err := s.New(ctx, toolCall("assignee", 1, "user", "stalled-task"), TaskNewArgs{
		Title: "Stalled work", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.New(ctx, toolCall("assignee", 1, "user", "other-task"), TaskNewArgs{
		Title: "Other work", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	row, err := q.GetTask(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	stalledAt := time.UnixMilli(row.NextCheckAt.Int64).Add(time.Minute)
	if err := s.tasks.ReconcileDue(ctx, stalledAt); err != nil {
		t.Fatal(err)
	}
	row, err = q.GetTask(ctx, info.ID)
	if err != nil || row.AttentionReason != "queued_stalled" {
		t.Fatalf("want queued_stalled attention, got %+v, %v", row, err)
	}
	var wakeID string
	if err := conn.QueryRowContext(ctx, `SELECT id FROM submissions WHERE session_id = 1 AND source = 'wake' AND id LIKE ?`,
		tasksvc.AttentionWakePrefix(row.ID, row.Generation)+"%").Scan(&wakeID); err != nil {
		t.Fatalf("missing Main attention wake: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO submissions (id, session_id, content, status, created_at, source, origin) VALUES
		('monitor:1', 1, 'check', 'pending', 1, 'wake', ''),
		(?, 1, 'other attention', 'pending', 1, 'wake', '')`,
		tasksvc.AttentionWakePrefix(other.ID, 1)+"queued_stalled:999"); err != nil {
		t.Fatal(err)
	}

	// When unrelated wakes or a user turn try action=resume, Then dex refuses.
	for _, tc := range []struct {
		name   string
		source string
	}{
		{"monitor wake", "monitor:1"},
		{"other task attention wake", tasksvc.AttentionWakePrefix(other.ID, 1) + "queued_stalled:999"},
		{"user turn", "user"},
	} {
		if _, err := s.Update(ctx, toolCall("assignee", 1, tc.source, "reject-"+tc.name), TaskUpdateArgs{
			ID: info.Key, Action: "resume",
		}); !errors.Is(err, tasksvc.ErrForbidden) {
			t.Fatalf("%s: got %v, want ErrForbidden", tc.name, err)
		}
	}

	// And when the Task is stopped, even the matching attention wake cannot resume it.
	if _, err := conn.ExecContext(ctx, `UPDATE tasks SET stopped = 1 WHERE id = ?`, row.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, toolCall("assignee", 1, wakeID, "resume-stopped"), TaskUpdateArgs{
		ID: info.Key, Action: "resume",
	}); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("stopped task resume: got %v, want ErrForbidden", err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE tasks SET stopped = 0 WHERE id = ?`, row.ID); err != nil {
		t.Fatal(err)
	}

	// When Main calls action=resume during the bound live wake, Then delivery restarts and auto_resumes becomes 1.
	oldSession := row.ResponsibleSessionID.Int64
	resumed, err := s.Update(ctx, toolCall("assignee", 1, wakeID, "resume-ok"), TaskUpdateArgs{
		ID: info.Key, Action: "resume", Note: "Restarting stalled delivery",
	})
	if err != nil {
		t.Fatalf("bound wake resume failed: %v", err)
	}
	after, err := q.GetTask(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Generation != row.Generation+1 || after.AutoResumes != 1 || after.AttentionReason != "" ||
		!after.ResponsibleSessionID.Valid || after.ResponsibleSessionID.Int64 == oldSession || resumed.Status != tasksvc.StatusInProgress {
		t.Fatalf("unexpected resumed state: after=%+v resumed=%+v", after, resumed)
	}
}

func TestUserExhaustedAutoResumeNotifiesOwnerDirectly(t *testing.T) {
	t.Parallel()
	// Given a Task whose auto_resumes budget is already exhausted (1).
	s, conn := openTools(t)
	ctx := t.Context()
	q := sqlc.New(conn)

	info, err := s.New(ctx, toolCall("assignee", 1, "user", "budget-task"), TaskNewArgs{
		Title: "Repeat stall", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE tasks SET auto_resumes = 1 WHERE id = ?`, info.ID); err != nil {
		t.Fatal(err)
	}
	row, err := q.GetTask(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}

	// When the Task hits attention again, Then dex notifies the Owner directly and does not wake Main.
	if err := s.tasks.ReconcileDue(ctx, time.UnixMilli(row.NextCheckAt.Int64).Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	var mainWakes, notices int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE session_id = 1 AND source = 'wake' AND id LIKE 'task-attention:%'`).Scan(&mainWakes); err != nil || mainWakes != 0 {
		t.Fatalf("expected 0 Main wakes when auto_resumes>=1, got %d, %v", mainWakes, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel = 'web' AND source_submission_id = 'user'`).Scan(&notices); err != nil || notices != 1 {
		t.Fatalf("expected 1 direct Owner notice when auto_resumes>=1, got %d, %v", notices, err)
	}
}

func TestUserOwnerOriginControlsHeldCancelAndClose(t *testing.T) {
	t.Parallel()
	// Given channel policies where telegram:owner and web are Owner origins, while telegram:guest is user-only.
	s, conn := openTools(t)
	s.ConfigureChannelOrigins(
		func(origin string) bool {
			return origin == "web" || origin == "telegram:owner" || origin == "telegram:guest"
		},
		func(origin string) bool { return origin == "web" || origin == "telegram:owner" },
	)
	ctx := t.Context()
	if _, err := conn.ExecContext(ctx, `INSERT INTO submissions (id, session_id, content, status, created_at, source, origin) VALUES
		('guest-turn', 1, 'guest', 'pending', 1, 'user', 'telegram:guest'),
		('owner-tg-turn', 1, 'owner', 'pending', 1, 'user', 'telegram:owner')`); err != nil {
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

	// When a non-Owner channel user or a wake tries to cancel a held Task or mark it done, Then dex refuses.
	if _, err := s.Update(ctx, toolCall("assignee", 1, "guest-turn", "guest-cancel"), TaskUpdateArgs{ID: t1.Key, Status: tasksvc.StatusCancelled}); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("guest cancel held task: got %v, want ErrForbidden", err)
	}
	if _, err := s.Update(ctx, toolCall("assignee", 1, "guest-turn", "guest-done"), TaskUpdateArgs{ID: t2.Key, Status: tasksvc.StatusDone, Result: "done"}); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("guest close task: got %v, want ErrForbidden", err)
	}
	if _, err := s.Update(ctx, toolCall("assignee", 1, "wake", "wake-done"), TaskUpdateArgs{ID: t2.Key, Status: tasksvc.StatusDone, Result: "done"}); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("wake close task: got %v, want ErrForbidden", err)
	}

	// When an Owner channel or Web direct user turn cancels a held Task or closes it, Then both succeed.
	if cancelled, err := s.Update(ctx, toolCall("assignee", 1, "owner-tg-turn", "owner-tg-cancel"), TaskUpdateArgs{ID: t1.Key, Status: tasksvc.StatusCancelled}); err != nil || cancelled.Status != tasksvc.StatusCancelled {
		t.Fatalf("owner channel cancel: %+v, %v", cancelled, err)
	}
	if closed, err := s.Update(ctx, toolCall("assignee", 1, "owner-tg-turn", "owner-tg-done"), TaskUpdateArgs{ID: t2.Key, Status: tasksvc.StatusDone, Result: "Verified by Owner"}); err != nil || closed.Status != tasksvc.StatusDone {
		t.Fatalf("owner channel close: %+v, %v", closed, err)
	}
}

func TestUserCloseForOwnerFencesActiveWorkAndExecutionStallEscalates(t *testing.T) {
	t.Parallel()
	s, conn := openTools(t)
	ctx := t.Context()
	q := sqlc.New(conn)

	// Part 1: CloseForOwner with active work fences old delivery, clears auto_resumes, and sends no extra decision notice.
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
	if _, err := conn.ExecContext(ctx, `UPDATE tasks SET auto_resumes = 1 WHERE id = ?`, before.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, toolCall("assignee", 1, "user", "owner-close-active"), TaskUpdateArgs{
		ID: active.Key, Status: tasksvc.StatusDone, Result: "Owner confirmed completion",
	}); err != nil {
		t.Fatalf("CloseForOwner on active work failed: %v", err)
	}
	after, err := q.GetTask(ctx, active.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != tasksvc.StatusDone || after.Generation != before.Generation+1 || after.ResponsibleSessionID.Valid || after.AutoResumes != 0 || after.AcceptanceResult != "Owner confirmed completion" {
		t.Fatalf("unexpected closed active Task: %+v", after)
	}
	var abortPending int64
	if err := conn.QueryRowContext(ctx, `SELECT abort_pending FROM sessions WHERE id = ?`, oldSession).Scan(&abortPending); err != nil || abortPending != 1 {
		t.Fatalf("old delivery Session was not retired: abort_pending=%d, %v", abortPending, err)
	}
	var notices int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel = 'web' AND source_submission_id = 'user'`).Scan(&notices); err != nil || notices != 0 {
		t.Fatalf("CloseForOwner should not emit redundant decision notice: %d, %v", notices, err)
	}

	// Part 2: CloseForOwner on in_review reuses existing acceptance_result when result is omitted.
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
		t.Fatalf("CloseForOwner on in_review did not reuse acceptance result: %+v, %v", closed, err)
	}

	// Part 3: execution_stalled triggers when oldest admitted input >= 2h with no active process/monitor.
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
	admittedUnder2h := now.Add(-1 * time.Hour).UnixMilli()
	if _, err := conn.ExecContext(ctx, `UPDATE submissions SET admitted_at = ? WHERE session_id = ?`, admittedUnder2h, stallRow.ResponsibleSessionID.Int64); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE tasks SET next_check_at = ? WHERE id = ?`, now.UnixMilli(), stallRow.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.ReconcileDue(ctx, now); err != nil {
		t.Fatal(err)
	}
	check1, err := q.GetTask(ctx, stallRow.ID)
	if err != nil || check1.AttentionReason != "" {
		t.Fatalf("admitted <2h should defer quietly, got %+v, %v", check1, err)
	}

	admittedOver2h := now.Add(-2 * time.Hour).UnixMilli()
	if _, err := conn.ExecContext(ctx, `UPDATE submissions SET admitted_at = ? WHERE session_id = ?`, admittedOver2h, stallRow.ResponsibleSessionID.Int64); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE tasks SET next_check_at = ? WHERE id = ?`, now.UnixMilli(), stallRow.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.ReconcileDue(ctx, now); err != nil {
		t.Fatal(err)
	}
	check2, err := q.GetTask(ctx, stallRow.ID)
	if err != nil || check2.AttentionReason != "execution_stalled" {
		t.Fatalf("admitted >=2h should trigger execution_stalled, got %+v, %v", check2, err)
	}
}
