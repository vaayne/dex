package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUserTaskRunnerMigrationUpDownUp(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 20261228180000); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if migration, err := provider.UpByOne(ctx); err != nil || migration.Source.Version != 20261228190000 {
			t.Fatalf("ephemeral Runner migration up: %+v, %v", migration, err)
		}
		var tables int
		if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name IN ('task_ephemeral_configs', 'task_runner_leases', 'task_runner_collaborators', 'task_runner_sessions')").Scan(&tables); err != nil || tables != 4 {
			t.Fatalf("migration installed %d tables: %v", tables, err)
		}
		if i == 0 {
			if _, err := provider.Down(ctx); err != nil {
				t.Fatal(err)
			}
			if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name IN ('task_ephemeral_configs', 'task_runner_leases', 'task_runner_collaborators', 'task_runner_sessions', 'check_task_runner_submission')").Scan(&tables); err != nil || tables != 0 {
				t.Fatalf("migration down left %d objects: %v", tables, err)
			}
		}
	}
}
