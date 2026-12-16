package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
)

func TestUserKeepsSplitTasksAfterSplitAndDependenciesAreRemoved(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	// Given a database with a split Task whose in-progress children wait on a
	// sibling, and one of them already needs attention.
	m, err := goose.NewProvider(goose.DialectSQLite3, old, migrationFS(t, func(name string) bool {
		return name < "20261216090000_drop_task_dependencies.sql"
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
		`INSERT INTO tasks (id, assignee_bot_id, title, status, number, created_at, updated_at, authorized_by_root_id, next_check_at) VALUES
			('root', 'assignee', 'Release', 'in_progress', 1, 1, 1, 'root', 500)`,
		`INSERT INTO tasks (id, assignee_bot_id, title, status, number, created_at, updated_at, parent_task_id, authorized_by_root_id, next_check_at) VALUES
			('build', 'assignee', 'Build', 'in_progress', 2, 1, 1, 'root', 'root', 500),
			('publish', 'assignee', 'Publish', 'in_progress', 3, 1, 1, 'root', 'root', 500),
			('announce', 'assignee', 'Announce', 'in_progress', 4, 1, 1, 'root', 'root', NULL)`,
		`INSERT INTO task_dependencies (task_id, depends_on_task_id, created_at) VALUES ('publish', 'build', 1), ('announce', 'build', 1)`,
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

	// Then every Task stays, the split schema is gone, and the waiting Task is due
	// now. The Task that needs attention keeps no check time, so reconcile does
	// not pick it up every minute.
	q := sqlc.New(conn)
	for _, tc := range []struct {
		id   string
		next int64
	}{{"root", 500}, {"build", 500}, {"publish", 0}} {
		task, err := q.GetTask(ctx, tc.id)
		if err != nil || task.Status != "in_progress" || !task.NextCheckAt.Valid || task.NextCheckAt.Int64 != tc.next {
			t.Fatalf("Task %s after upgrade = %+v, %v; want in_progress due at %d", tc.id, task, err, tc.next)
		}
	}
	if task, err := q.GetTask(ctx, "announce"); err != nil || task.Status != "in_progress" || task.NextCheckAt.Valid {
		t.Fatalf("Task announce after upgrade = %+v, %v; want in_progress with no check time", task, err)
	}
	var leftovers int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema
		WHERE name IN ('task_dependencies', 'task_dependencies_upstream', 'tasks_parent')`).Scan(&leftovers); err != nil || leftovers != 0 {
		t.Fatalf("split schema objects left = %d, %v; want 0", leftovers, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('tasks')
		WHERE name IN ('parent_task_id', 'authorized_by_root_id')`).Scan(&leftovers); err != nil || leftovers != 0 {
		t.Fatalf("split columns left = %d, %v; want 0", leftovers, err)
	}
	rows, err := conn.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		t.Fatal("foreign key violations after the upgrade")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
