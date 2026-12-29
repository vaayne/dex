package db_test

import (
	"database/sql"
	"path/filepath"
	"strings"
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

func TestUserUpgradeBlocksRetiredRunners(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.UpTo(ctx, 20261229110716); err != nil {
		t.Fatal(err)
	}
	// Given an ordinary machine and a saved cloud credential.
	exec := func(q string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO runners(id,name,kind,secret,created_at,updated_at) VALUES ('a','A','runner','keep',1,1),('b','B','e2b','old',1,1)")
	// When either retired configuration exists, the upgrade must stop before it changes access.
	blocked := func() {
		t.Helper()
		if _, err := p.Up(ctx); err == nil || !strings.Contains(err.Error(), "retire_managed_runners_before_upgrade") {
			t.Fatalf("expected retired Runner guard, got %v", err)
		}
	}
	blocked()
	exec("DELETE FROM runners WHERE id='b'; INSERT INTO docker_runner_hosts VALUES ('a','image','origin')")
	blocked()
	exec("DELETE FROM docker_runner_hosts")
	exec("INSERT INTO bot_deletions(bot_id,runner_sandbox_id,created_at) VALUES ('gone','instance',1)")
	blocked()
	exec("DELETE FROM bot_deletions; INSERT INTO task_runner_leases(runner_id,task_id,generation) VALUES ('a','old',1)")
	blocked()
	exec("DELETE FROM task_runner_leases")
	// Then a clean upgrade keeps ordinary credentials and removes the old tables.
	if _, err = p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM runners WHERE secret='keep' AND NOT EXISTS(SELECT 1 FROM sqlite_schema WHERE name IN ('docker_runner_hosts','task_runner_leases'))").Scan(&n); err != nil || n != 1 {
		t.Fatalf("retained machines %d: %v", n, err)
	}
}
