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

func TestUserUpgradeKeepsOrdinaryRunnerBindings(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "control.sqlite")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	// Given a previous installation with an SSH Runner and a pending Bot deletion.
	if _, err := p.UpTo(ctx, 20261229110716); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO runners(id, name, kind, config, secret, created_at, updated_at)
VALUES ('build', 'Build', 'ssh', '{"host":"build.test"}', 'fixture', 1, 1);
INSERT INTO bots(id, name, model_provider, model_id, runner_id, created_at)
VALUES ('default', 'Dex', '', '', 'build', 1);
INSERT INTO sessions(id, bot_id, channel_key, created_at, runner_id, execution_id)
VALUES (1, 'default', 'session:1', 1, 'build', 42);
INSERT INTO bot_deletions(bot_id, created_at, last_error) VALUES ('gone', 1, 'retry');`); err != nil {
		t.Fatal(err)
	}
	// Reach unified v4 schema and link session 42 to its native conversation before
	// the remaining migrations run.
	if _, err := p.UpTo(ctx, 20261231100000); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO exec_record_ids(id,bot_id,record_type) VALUES (42,'default','conversation');
INSERT INTO exec_conversations(id,owner_conversation_id,owner_task_id,record) VALUES (42,NULL,NULL,'{"id":42}');`); err != nil {
		t.Fatal(err)
	}
	// When the database upgrades, only the unused schema is removed.
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	var kept, obsolete int
	if err := conn.QueryRowContext(ctx, `
SELECT count(*) FROM runners r
JOIN bots b ON b.id = 'default'
JOIN sessions s ON s.bot_id = b.id AND s.runner_id = r.id
WHERE r.id = 'build' AND r.kind = 'ssh' AND r.config = '{"host":"build.test"}'
  AND r.secret = 'fixture' AND s.execution_id = 42
  AND EXISTS (SELECT 1 FROM bot_deletions WHERE bot_id = 'gone' AND last_error = 'retry')
  AND NOT EXISTS (SELECT 1 FROM pragma_foreign_key_check)`).Scan(&kept); err != nil || kept != 1 {
		t.Fatalf("ordinary bindings after upgrade = %d: %v", kept, err)
	}
	if err := conn.QueryRowContext(ctx, `
SELECT (SELECT count(*) FROM sqlite_schema WHERE name IN (
    'docker_runner_hosts', 'docker_runners', 'task_ephemeral_configs', 'task_runner_leases',
    'task_runner_collaborators', 'task_runner_sessions', 'check_docker_runner_submission',
    'check_task_runner_submission'))
  + (SELECT count(*) FROM pragma_table_info('bots') WHERE name = 'runner_sandbox_id')
  + (SELECT count(*) FROM pragma_table_info('bot_deletions') WHERE name IN ('runner_id', 'runner_sandbox_id'))`).Scan(&obsolete); err != nil || obsolete != 0 {
		t.Fatalf("obsolete schema objects after upgrade = %d: %v", obsolete, err)
	}
}
