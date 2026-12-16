package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
)

func TestUserDropsTaskWaitsAndReschedulesUnresolvedWaitingTasks(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })

	// Given a database from before dropping task_waits with:
	// - an in_progress Task with an unresolved wait and next_check_at = 500,
	// - an in_progress Task with an unresolved wait and next_check_at = NULL (needs attention),
	// - an in_progress Task with only a resolved wait and next_check_at = 500,
	// - an in_progress Task with no waits and next_check_at = 500.
	m, err := goose.NewProvider(goose.DialectSQLite3, old, migrationFS(t, func(name string) bool {
		return name < "20261216090200_drop_task_waits.sql"
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('assignee', 'Assignee', 'faux', 'echo', 1)`,
		`INSERT INTO task_numbers (number) VALUES (1), (2), (3), (4)`,
		`INSERT INTO tasks (id, assignee_bot_id, title, status, number, created_at, updated_at, next_check_at) VALUES
			('waiting', 'assignee', 'Waiting task', 'in_progress', 1, 1, 1, 500),
			('attention', 'assignee', 'Needs attention task', 'in_progress', 2, 1, 1, NULL),
			('resolved', 'assignee', 'Resolved wait task', 'in_progress', 3, 1, 1, 500),
			('plain', 'assignee', 'Plain task', 'in_progress', 4, 1, 1, 500)`,
		`INSERT INTO events (id, namespace, event_type, objects, revision, content, source_url, occurred_at, received_at, task_id, disposition) VALUES
			('ev-1', 'ci/local', 'check.success', '[]', 'r1', 'ok', '', 10, 11, 'resolved', 'attached')`,
		`INSERT INTO task_waits (task_id, namespace, object_type, object_key, event_type, revision, after_at, resolved_by) VALUES
			('waiting', 'ci/local', 'pull', '1', 'check.success', 'r1', 1, NULL),
			('attention', 'ci/local', 'pull', '2', 'check.success', 'r1', 1, NULL),
			('resolved', 'ci/local', 'pull', '3', 'check.success', 'r1', 1, 'ev-1')`,
	} {
		if _, err := old.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("fixture %q: %v", stmt, err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	// When Dex opens the database and applies the migration.
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	// Then waiting becomes due now, attention stays unscheduled, resolved/plain stay untouched,
	// task_waits is gone, and foreign keys stay intact.
	q := sqlc.New(conn)
	for _, tc := range []struct {
		id   string
		next int64
	}{{"waiting", 0}, {"resolved", 500}, {"plain", 500}} {
		task, err := q.GetTask(ctx, tc.id)
		if err != nil || task.Status != "in_progress" || !task.NextCheckAt.Valid || task.NextCheckAt.Int64 != tc.next {
			t.Fatalf("Task %s after upgrade = %+v, %v; want in_progress due at %d", tc.id, task, err, tc.next)
		}
	}
	if task, err := q.GetTask(ctx, "attention"); err != nil || task.Status != "in_progress" || task.NextCheckAt.Valid {
		t.Fatalf("Task attention after upgrade = %+v, %v; want in_progress with NULL next_check_at", task, err)
	}
	var leftovers int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema
		WHERE name IN ('task_waits', 'task_waits_open')`).Scan(&leftovers); err != nil || leftovers != 0 {
		t.Fatalf("task_waits schema objects left = %d, %v; want 0", leftovers, err)
	}
	assertIntactSchema(t, conn)
}
