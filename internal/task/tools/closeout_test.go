package tools

import (
	"errors"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func TestUserTaskToolsFollowSingleACLRule(t *testing.T) {
	t.Parallel()
	s, conn := openTools(t)
	ctx := t.Context()
	q := sqlc.New(conn)

	// Given child Sessions and automation / wake / child inputs.
	if _, err := conn.ExecContext(ctx, `INSERT INTO sessions (id, bot_id, channel_key, execution_id, created_at, parent_id) VALUES
		(7, 'assignee', 'chat:worker', 7, 1, 1), (8, 'reviewer', 'chat:worker', 8, 1, 2), (9, 'assignee', 'chat:worker-2', 9, 1, 5)`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO submissions (id, session_id, content, status, created_at, origin, source, parent_request_id) VALUES
		('auto-turn', 1, 'x', 'pending', 1, '', 'automation', NULL),
		('child-message', 1, 'x', 'pending', 1, '', 'child', 'user'),
		('main-wake', 1, 'x', 'pending', 1, '', 'wake', NULL),
		('rev-user-live', 2, 'x', 'pending', 1, 'web', 'user', NULL),
		('session-user-live', 5, 'x', 'pending', 1, 'web', 'user', NULL),
		('session-wake', 5, 'x', 'pending', 1, '', 'wake', NULL),
		('worker-turn', 7, 'x', 'pending', 1, '', 'parent', 'user')`); err != nil {
		t.Fatal(err)
	}

	create := func(title, status string) string {
		t.Helper()
		task, err := s.tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
			AssigneeBotID: "assignee", Title: title, Status: status,
		})
		if err != nil {
			t.Fatal(err)
		}
		return tasksvc.FormatKey(task.Number)
	}
	active := create("Ship the fix", tasksvc.StatusInProgress)
	ready := create("Start later", tasksvc.StatusReady)
	main := func(source, key string) engine.TaskContext { return toolCall("assignee", 1, source, key) }
	update := func(c engine.TaskContext, a TaskUpdateArgs) error { _, err := s.Update(ctx, c, a); return err }

	decision := func(key, bot, toolKey string) engine.TaskContext {
		t.Helper()
		var chat, execution int64
		var request string
		row, err := tasksvc.Lookup(ctx, q, key)
		if err != nil {
			t.Fatal(err)
		}
		err = conn.QueryRowContext(ctx, `SELECT c.id, s.id FROM tasks t JOIN sessions c ON c.id = t.responsible_session_id
		JOIN submissions s ON s.session_id = c.id WHERE t.id = ? AND s.source = 'task' AND s.status = 'pending'`, row.ID).Scan(&chat, &request)
		if err != nil {
			t.Fatal(err)
		}
		execution = 100 + chat
		if _, err := conn.ExecContext(ctx, `UPDATE sessions SET execution_id = ? WHERE id = ?`, execution, chat); err != nil {
			t.Fatal(err)
		}
		return toolCall(bot, execution, request, toolKey)
	}

	// Only the Task Owner Main can close, and only the active responsible Session can submit a result.
	for _, tc := range []struct {
		name string
		want error
		call func() error
	}{
		{"non-Main wake cannot close", tasksvc.ErrForbidden, func() error {
			return update(toolCall("assignee", 5, "session-wake", "sess-wake-done"), TaskUpdateArgs{ID: active, Status: "done"})
		}},
		{"ordinary Chat cannot close", tasksvc.ErrForbidden, func() error {
			return update(toolCall("assignee", 5, "session-user-live", "chat-done"), TaskUpdateArgs{ID: active, Status: "done"})
		}},
		{"Main cannot submit for review", tasksvc.ErrForbidden, func() error {
			return update(main("user", "main-review"), TaskUpdateArgs{ID: active, Status: "in_review", Result: "Verified"})
		}},
		{"child cannot close", tasksvc.ErrForbidden, func() error {
			return update(toolCall("assignee", 7, "worker-turn", "child-done"), TaskUpdateArgs{ID: active, Status: "done"})
		}},
		{"other Bot Main cannot close", tasksvc.ErrForbidden, func() error {
			return update(toolCall("reviewer", 2, "rev-user-live", "rev-done"), TaskUpdateArgs{ID: active, Status: "done"})
		}},
		{"other Bot Main cannot submit for review", tasksvc.ErrForbidden, func() error {
			return update(toolCall("reviewer", 2, "rev-user-live", "rev-submit"), TaskUpdateArgs{ID: active, Status: "in_review"})
		}},
		{"done with rename", tasksvc.ErrInvalid, func() error {
			return update(main("user", "done-rename"), TaskUpdateArgs{ID: active, Status: "done", Title: "Renamed"})
		}},
		{"delivery Session cannot set done", tasksvc.ErrForbidden, func() error {
			return update(decision(active, "assignee", "deliv-done"), TaskUpdateArgs{ID: active, Status: "done", Result: "nope"})
		}},
	} {
		if err := tc.call(); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}

	// Delivery Session can submit for review.
	got, err := s.Update(ctx, decision(active, "assignee", "deliv-review"), TaskUpdateArgs{
		ID: active, Status: tasksvc.StatusInReview, Result: "Acceptance criteria verified",
	})
	if err != nil || got.Status != tasksvc.StatusInReview || got.AcceptanceResult != "Acceptance criteria verified" {
		t.Fatalf("delivery submit in_review = %+v, %v", got, err)
	}

	// Main on a wake turn can accept (done) and start ready Tasks.
	done, err := s.Update(ctx, main("main-wake", "main-wake-done"), TaskUpdateArgs{ID: active, Status: tasksvc.StatusDone})
	if err != nil || done.Status != tasksvc.StatusDone || done.AcceptanceResult != "Acceptance criteria verified" {
		t.Fatalf("Main wake accept = %+v, %v", done, err)
	}
	started, err := s.Update(ctx, main("child-message", "main-child-start"), TaskUpdateArgs{ID: ready, Status: tasksvc.StatusInProgress})
	if err != nil || started.Status != tasksvc.StatusInProgress {
		t.Fatalf("Main child turn start = %+v, %v", started, err)
	}

	// The new delivery can cancel its own work and retire its responsible Session.
	cancelled, err := s.Update(ctx, decision(ready, "assignee", "deliv-cancel"), TaskUpdateArgs{
		ID: ready, Status: tasksvc.StatusCancelled, Result: "Work no longer needed",
	})
	if err != nil || cancelled.Status != tasksvc.StatusCancelled || cancelled.ResponsibleSessionID != 0 {
		t.Fatalf("delivery cancel = %+v, %v", cancelled, err)
	}
}

func TestUserCannotSubmitReviewFromMismatchedOrStaleTaskInput(t *testing.T) {
	t.Parallel()
	s, conn := openTools(t)
	ctx := t.Context()
	q := sqlc.New(conn)
	makeTask := func(title string) (sqlc.Task, engine.TaskContext) {
		t.Helper()
		task, err := s.tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
			AssigneeBotID: "assignee", Title: title, Status: tasksvc.StatusInProgress,
		})
		if err != nil {
			t.Fatal(err)
		}
		return task, scopedToolCall(ctx, t, conn, task, title)
	}

	// Given two active delivery Sessions and a child of the target delivery.
	target, delivery := makeTask("Target")
	_, other := makeTask("Other")
	if _, err := conn.ExecContext(ctx, `UPDATE sessions SET bot_id = 'assignee', parent_id = ? WHERE id = 4`, target.ResponsibleSessionID.Int64); err != nil {
		t.Fatal(err)
	}
	if _, err := q.LinkTaskSession(ctx, sqlc.LinkTaskSessionParams{TaskID: target.ID, SessionID: 4, LinkedAt: 1}); err != nil {
		t.Fatal(err)
	}
	bindToolWorker(t, conn, "child-user")

	// When a different delivery receipt refers to the target, the session guard still applies.
	if _, err := conn.ExecContext(ctx, `UPDATE task_inputs SET task_id = ?, generation = ? WHERE submission_id = ?`,
		target.ID, target.Generation, other.SourceRequestID); err != nil {
		t.Fatal(err)
	}
	review := TaskUpdateArgs{ID: target.ID, Status: tasksvc.StatusInReview, Result: "Verified"}
	if got, err := s.Update(ctx, toolCall("assignee", 4, "child-user", "child-review"), review); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Errorf("child review: status=%q err=%v, want ErrForbidden", got.Status, err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE task_inputs SET generation = generation - 1 WHERE submission_id = ?`, delivery.SourceRequestID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Update(ctx, delivery, review); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Errorf("stale input review: status=%q err=%v, want ErrForbidden", got.Status, err)
	}
	// The other delivery receipt is the only current receipt left after the stale binding.
	if _, err := conn.ExecContext(ctx, `UPDATE submissions SET status = 'done' WHERE id = 'child-user'`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Update(ctx, other, review); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Errorf("mismatched delivery review: status=%q err=%v, want ErrForbidden", got.Status, err)
	}
}

func TestUserOldDeliveryCannotCancelReassignedTask(t *testing.T) {
	t.Parallel()
	s, conn := openTools(t)
	ctx := t.Context()
	q := sqlc.New(conn)

	// Given a delivery that has submitted its work for review.
	task, err := s.tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "assignee", Title: "Verify", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	delivery := scopedToolCall(ctx, t, conn, task, "review")
	if _, err := s.Update(ctx, delivery, TaskUpdateArgs{
		ID: task.ID, Status: tasksvc.StatusInReview, Result: "Verified",
	}); err != nil {
		t.Fatal(err)
	}

	// A user input admitted in the review state has no task_inputs binding.
	if _, err := conn.ExecContext(ctx, `INSERT INTO submissions
		(id, session_id, content, status, created_at, admitted_at, origin, source)
		VALUES ('while-reviewing', ?, 'Review follow-up', 'pending', 2, 2, 'web', 'user')`,
		task.ResponsibleSessionID.Int64); err != nil {
		t.Fatal(err)
	}
	// When the user reassigns the Task, the old delivery is still stopping.
	moved, err := s.Update(ctx, toolCall("assignee", 1, "user", "reassign"), TaskUpdateArgs{
		ID: task.ID, AssigneeBotID: new("reviewer"),
	})
	if err != nil || moved.Status != tasksvc.StatusInProgress {
		t.Fatalf("reassign = %+v, %v", moved, err)
	}
	old, err := q.GetSession(ctx, task.ResponsibleSessionID.Int64)
	if err != nil || old.AbortPending != 1 {
		t.Fatalf("old session abort = %d, %v", old.AbortPending, err)
	}
	// The old delivery cannot cancel the replacement while its input still looks live.
	got, err := s.Update(ctx, toolCall("assignee", delivery.ConversationID, "while-reviewing", "late-cancel"), TaskUpdateArgs{
		ID: task.ID, Status: tasksvc.StatusCancelled,
	})
	if !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("old delivery call = status %q, err %v; want ErrForbidden", got.Status, err)
	}
	current, err := q.GetTask(ctx, task.ID)
	if err != nil || current.Status != tasksvc.StatusInProgress ||
		current.ResponsibleSessionID.Int64 != moved.ResponsibleSessionID || current.Revision != moved.Revision {
		t.Fatalf("reassigned Task changed after rejected cancel: %+v, %v", current, err)
	}
}

func TestReassignmentCannotGrantAcceptance(t *testing.T) {
	s, conn := openTools(t)
	ctx := t.Context()
	if _, err := conn.ExecContext(ctx, `UPDATE submissions SET status='pending' WHERE id='other-user'`); err != nil {
		t.Fatal(err)
	}
	other := func(key string) engine.TaskContext { return toolCall("other", 3, "other-user", key) }
	item, err := s.New(ctx, other("create"), TaskNewArgs{Title: "Verify", AssigneeBotID: new("assignee")})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := s.Update(ctx, other("assign"), TaskUpdateArgs{ID: item.Key, AssigneeBotID: new("other")})
	if err != nil || updated.OwnerBotID != "assignee" || updated.AssigneeBotID != "other" {
		t.Fatalf("roles: %+v, %v", updated, err)
	}
	done := TaskUpdateArgs{ID: item.Key, Status: "done", Result: "Verified"}
	if _, err := s.Update(ctx, other("accept"), done); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("creator and Executor accepted: %v", err)
	}
	if _, err := s.Update(ctx, toolCall("assignee", 1, "user", "accept"), done); err != nil {
		t.Fatal(err)
	}
}
