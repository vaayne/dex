package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUserTaskDockerMigrationPreservesRunnerAcrossRollback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "control.sqlite")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	const p0 = 20261228180000
	const p1 = 20261228190000
	if _, err := provider.UpTo(ctx, p0); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"INSERT INTO runners (id, name, kind, config, created_at, updated_at) VALUES ('host','Host','runner','{}',0,0), ('work','Work','runner','{}',0,0)",
		"INSERT INTO docker_runner_hosts (runner_id, image_id, origin) VALUES ('host', 'image', 'https://example.test')",
		"INSERT INTO docker_runners (runner_id, host_id, marker, phase) VALUES ('work','host','marker','ready')",
	} {
		if _, err := conn.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 2 {
		if _, err := provider.UpTo(ctx, p1); err != nil {
			t.Fatal(err)
		}
		var marker, reason string
		var minutes, activity int64
		if err := conn.QueryRowContext(ctx, "SELECT marker, stop_reason, idle_stop_minutes, last_activity_at FROM docker_runners WHERE runner_id = 'work'").Scan(&marker, &reason, &minutes, &activity); err != nil {
			t.Fatal(err)
		}
		if marker != "marker" || reason != "" || minutes != 0 || activity != 0 {
			t.Fatalf("Runner after migration %d = %q, %q, %d, %d", i+1, marker, reason, minutes, activity)
		}
		if i == 0 {
			if _, err := provider.Down(ctx); err != nil {
				t.Fatal(err)
			}
			if err := conn.QueryRowContext(ctx, "SELECT marker FROM docker_runners WHERE runner_id = 'work'").Scan(&marker); err != nil || marker != "marker" {
				t.Fatalf("Runner after rollback = %q, %v", marker, err)
			}
		}
	}
	assertIntactSchema(t, conn)
}
