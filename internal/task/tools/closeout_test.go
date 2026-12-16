package tools

import (
	"errors"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	tasksvc "github.com/recally-io/dex/internal/task"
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

	// Automation turns, non-Main wake turns, child Sessions, and unrelated Bots are rejected.
	for _, tc := range []struct {
		name string
		want error
		call func() error
	}{
		{"automation turn on Main", tasksvc.ErrForbidden, func() error {
			return update(main("auto-turn", "auto-done"), TaskUpdateArgs{ID: active, Status: "done"})
		}},
		{"non-Main wake turn", tasksvc.ErrForbidden, func() error {
			return update(toolCall("assignee", 5, "session-wake", "sess-wake-done"), TaskUpdateArgs{ID: active, Status: "done"})
		}},
		{"non-Main user turn cannot manage", tasksvc.ErrForbidden, func() error {
			return update(toolCall("assignee", 5, "session-user-live", "sess-user-rename"), TaskUpdateArgs{ID: ready, Title: "Renamed"})
		}},
		{"non-Main user turn cannot create", tasksvc.ErrForbidden, func() error {
			_, err := s.New(ctx, toolCall("assignee", 5, "session-user-live", "sess-user-new"), TaskNewArgs{Title: "New"})
			return err
		}},
		{"Main cannot submit for review", tasksvc.ErrForbidden, func() error {
			return update(main("user", "main-review"), TaskUpdateArgs{ID: active, Status: "in_review", Result: "Verified"})
		}},
		{"child Session cannot update", ErrInvalid, func() error {
			return update(toolCall("assignee", 7, "worker-turn", "child-done"), TaskUpdateArgs{ID: active, Status: "done"})
		}},
		{"unrelated Bot cannot see Task", ErrInvalid, func() error {
			return update(toolCall("reviewer", 2, "rev-user-live", "rev-submit"), TaskUpdateArgs{ID: active, Status: "in_review"})
		}},
		{"create on wake turn", tasksvc.ErrForbidden, func() error {
			_, err := s.New(ctx, main("main-wake", "wake-new"), TaskNewArgs{Title: "New"})
			return err
		}},
		{"done with rename", ErrInvalid, func() error {
			return update(main("user", "done-rename"), TaskUpdateArgs{ID: active, Status: "done", Title: "Renamed"})
		}},
		{"delivery Session cannot set done", tasksvc.ErrForbidden, func() error {
			return update(decision(active, "assignee", "deliv-done"), TaskUpdateArgs{ID: active, Status: "done", Result: "nope"})
		}},
		{"delivery Session cannot set ready", tasksvc.ErrForbidden, func() error {
			return update(decision(active, "assignee", "deliv-ready"), TaskUpdateArgs{ID: active, Status: "ready"})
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
