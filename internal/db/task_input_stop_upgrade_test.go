package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/recally-io/dex/internal/db"
)

const stopSupersededTaskInputsMigration = "20261218100000_stop_superseded_task_inputs.sql"

func TestUserUpgradeStopsSupersededTaskInputs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, old, migrationFS(t, func(name string) bool {
		return name < stopSupersededTaskInputsMigration
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('assignee', 'Assignee', 'faux', 'echo', 1)`,
		`INSERT INTO sessions (id, bot_id, channel_key, created_at, abort_pending) VALUES
			(1, 'assignee', 'chat:old', 1, 1),
			(2, 'assignee', 'chat:ordinary', 1, 0),
			(3, 'assignee', 'chat:old-wake', 1, 1),
			(4, 'assignee', 'chat:current', 1, 0)`,
		`INSERT INTO task_numbers (number) VALUES (1), (2)`,
		`INSERT INTO tasks (id, assignee_bot_id, title, status, number, generation, created_at, updated_at) VALUES
			('old-task', 'assignee', 'Old delivery', 'ready', 1, 2, 1, 1),
			('current-task', 'assignee', 'Current delivery', 'ready', 2, 1, 1, 1)`,
		`INSERT INTO task_sessions (task_id, session_id, linked_at) VALUES ('old-task', 1, 1)`,
		`INSERT INTO submissions (id, session_id, content, status, created_at, settled_at, admitted_at, origin, source) VALUES
			('stale-pending-user', 1, 'old user command', 'pending', 10, NULL, NULL, 'web', 'user'),
			('stale-admitted-user', 1, 'admitted old user', 'pending', 11, NULL, 123, 'web', 'user'),
			('stale-pending-wake', 3, '{"items":[{"taskKey":"T-1","reason":"assigned"}]}', 'pending', 12, NULL, NULL, '', 'task'),
			('stale-done', 1, 'done old', 'done', 5, 50, 20, 'web', 'user'),
			('stale-unanswered', 1, 'withdrawn old', 'unanswered', 6, 60, 21, 'web', 'user'),
			('current-pending-wake', 4, '{"items":[{"taskKey":"T-2","reason":"assigned"}]}', 'pending', 13, NULL, NULL, '', 'task'),
			('unbound-chat', 2, 'ordinary chat', 'pending', 14, NULL, NULL, 'web', 'user')`,
		`UPDATE submissions SET answer = 'old answer', reason = NULL WHERE id = 'stale-done'`,
		`UPDATE submissions SET reason = 'withdrawn' WHERE id = 'stale-unanswered'`,
		`INSERT INTO task_inputs (submission_id, task_id, generation) VALUES
			('stale-pending-user', 'old-task', 1),
			('stale-admitted-user', 'old-task', 1),
			('stale-pending-wake', 'old-task', 1),
			('stale-done', 'old-task', 1),
			('stale-unanswered', 'old-task', 1),
			('current-pending-wake', 'current-task', 1)`,
	} {
		if _, err := old.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("fixture %q: %v", stmt, err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	// When Dex opens the old database and applies the data migration.
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	// Pending receipts bound to an older Task generation become stopped with a settlement time,
	// while their existing admission marker, task_inputs binding, and native abort stay.
	for _, tc := range []struct {
		id         string
		admittedAt sql.NullInt64
	}{
		{"stale-pending-user", sql.NullInt64{}},
		{"stale-admitted-user", sql.NullInt64{Int64: 123, Valid: true}},
		{"stale-pending-wake", sql.NullInt64{}},
	} {
		var status, reason string
		var settledAt, admittedAt sql.NullInt64
		if err := conn.QueryRowContext(ctx, `SELECT status, coalesce(reason, ''), settled_at, admitted_at FROM submissions WHERE id = ?`, tc.id).
			Scan(&status, &reason, &settledAt, &admittedAt); err != nil {
			t.Fatal(err)
		}
		if status != "unanswered" || reason != "stopped" || !settledAt.Valid || settledAt.Int64 <= 0 || admittedAt != tc.admittedAt {
			t.Fatalf("upgraded receipt %s = status %q reason %q settled %+v admitted %+v; want unanswered/stopped with preserved admission",
				tc.id, status, reason, settledAt, admittedAt)
		}
	}
	// Already terminal receipts keep their outcome and settlement time.
	for _, tc := range []struct {
		id, status, reason, answer string
		settledAt                  int64
	}{
		{"stale-done", "done", "", "old answer", 50},
		{"stale-unanswered", "unanswered", "withdrawn", "", 60},
	} {
		var status, reason, answer string
		var settledAt int64
		if err := conn.QueryRowContext(ctx, `SELECT status, coalesce(reason, ''), coalesce(answer, ''), settled_at FROM submissions WHERE id = ?`, tc.id).
			Scan(&status, &reason, &answer, &settledAt); err != nil {
			t.Fatal(err)
		}
		if status != tc.status || reason != tc.reason || answer != tc.answer || settledAt != tc.settledAt {
			t.Fatalf("terminal receipt %s changed: %q/%q/%q/%d", tc.id, status, reason, answer, settledAt)
		}
	}
	// Unbound chat and current-generation input stay pending; the old wake no longer occupies its slot.
	for _, tc := range []struct {
		id      string
		pending int
	}{
		{"unbound-chat", 1},
		{"current-pending-wake", 1},
	} {
		var pending int
		if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE id = ? AND status = 'pending' AND admitted_at IS NULL`, tc.id).Scan(&pending); err != nil || pending != tc.pending {
			t.Fatalf("receipt %s pending = %d, %v; want %d", tc.id, pending, err, tc.pending)
		}
	}
	var oldPendingWakes int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE session_id = 3 AND source = 'task' AND status = 'pending' AND admitted_at IS NULL`).Scan(&oldPendingWakes); err != nil || oldPendingWakes != 0 {
		t.Fatalf("superseded wake still occupies the unadmitted slot: %d, %v", oldPendingWakes, err)
	}
	// Every binding and the native abort marker remain untouched.
	var bindings, oldBindings, currentBindings int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM task_inputs`).Scan(&bindings); err != nil || bindings != 6 {
		t.Fatalf("task_inputs bindings = %d, %v; want 6", bindings, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM task_inputs WHERE task_id = 'old-task' AND generation = 1`).Scan(&oldBindings); err != nil || oldBindings != 5 {
		t.Fatalf("old Task bindings = %d, %v; want 5", oldBindings, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM task_inputs WHERE task_id = 'current-task' AND generation = 1`).Scan(&currentBindings); err != nil || currentBindings != 1 {
		t.Fatalf("current Task bindings = %d, %v; want 1", currentBindings, err)
	}
	for _, tc := range []struct {
		id       int64
		aborting int
	}{{1, 1}, {3, 1}} {
		var aborting int
		if err := conn.QueryRowContext(ctx, `SELECT abort_pending FROM sessions WHERE id = ?`, tc.id).Scan(&aborting); err != nil || aborting != tc.aborting {
			t.Fatalf("Session %d abort_pending = %d, %v; want %d", tc.id, aborting, err, tc.aborting)
		}
	}
	assertIntactSchema(t, conn)
}
