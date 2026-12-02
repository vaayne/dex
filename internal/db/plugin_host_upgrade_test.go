package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/recally-io/dex/internal/db"
)

func TestUserKeepsWebhookHistoryWhenLegacySourcesAreRemoved(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	provider, err := goose.NewProvider(goose.DialectSQLite3, old, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	// Given a database with both legacy table names, Tasks, and wait history.
	if _, err := provider.UpTo(ctx, 20261129021402); err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(ctx, `
		CREATE TABLE webhook_sources (
		  id TEXT PRIMARY KEY, secret TEXT NOT NULL CHECK (length(secret) BETWEEN 32 AND 256),
		  task_agent_id TEXT REFERENCES bots(id), hold_unmatched INTEGER NOT NULL DEFAULT 0
		) STRICT;
		CREATE TABLE plugin_webhook_sources (
		  id TEXT PRIMARY KEY, secret TEXT NOT NULL CHECK (length(secret) BETWEEN 32 AND 256),
		  task_bot_id TEXT REFERENCES bots(id), hold_unmatched INTEGER NOT NULL DEFAULT 0
		) STRICT;
		INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot', 'Bot', '', '', 1);
		INSERT INTO webhook_sources VALUES ('calendar', hex(zeroblob(16)), 'bot', 1);
		INSERT INTO plugin_webhook_sources VALUES ('calendar', hex(zeroblob(16)), 'bot', 1);
		INSERT INTO enabled_plugins VALUES ('webhook');
		INSERT INTO applied_plugin_migrations VALUES ('webhook', 1, 1);
		INSERT INTO tasks (id, assignee_bot_id, title, number, created_at, updated_at, next_entry_seq, revision) VALUES ('task', 'bot', 'Ship', 42, 2, 3, 2, 4);
		INSERT INTO events (id, namespace, event_type, objects, revision, content, source_url, occurred_at, received_at, task_id, disposition)
		VALUES ('event', 'webhook/calendar', 'update', '[]', '', 'A received event', '', 2, 3, 'task', 'attached');
		INSERT INTO task_entries (task_id, seq, kind, content, created_at, event_id) VALUES ('task', 1, 'external', 'A received event', 3, 'event');
		INSERT INTO task_objects VALUES ('webhook/calendar', 'entry', '1', 'task'), ('email/mail', 'entry', '1', 'task');
		INSERT INTO task_waits (task_id, namespace, object_type, object_key, event_type, revision, after_at, resolved_by) VALUES
		('task','webhook/calendar','entry','1','update','',1,'event'), ('task','webhook/calendar','entry','1','update','',2,NULL),
		('task','webhook/deleted','entry','2','update','',2,NULL), ('task','email/mail','entry','1','update','',2,NULL);
	`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	// When Dex opens the workspace, it removes credentials and closes only legacy open waits.
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	assertTaskBoardRows(t, conn, `SELECT name FROM sqlite_schema WHERE name IN ('webhook_sources','plugin_webhook_sources')`)
	assertTaskBoardRows(t, conn, `SELECT name FROM enabled_plugins WHERE name='webhook'`)
	assertTaskBoardRows(t, conn, `SELECT plugin FROM applied_plugin_migrations WHERE plugin='webhook'`)
	assertTaskBoardRows(t, conn, `SELECT name FROM plugins`)
	assertTaskBoardRows(t, conn, `SELECT namespace FROM task_waits WHERE closed_at IS NOT NULL ORDER BY namespace`, "webhook/calendar", "webhook/deleted")
	assertTaskBoardRows(t, conn, `SELECT namespace FROM task_waits WHERE closed_at IS NULL AND resolved_by IS NULL`, "email/mail")
	assertTaskBoardRows(t, conn, `SELECT namespace FROM task_waits WHERE resolved_by='event' AND closed_at IS NULL`, "webhook/calendar")
	// The Timeline explains the closure and the Event and link still exist.
	assertTaskBoardRows(t, conn, `SELECT content FROM task_entries ORDER BY seq`, "A received event", "Closed waits because Dex removed the legacy Webhook plugin.")
	assertTaskBoardRows(t, conn, `SELECT printf('%d/%d', revision, next_entry_seq) FROM tasks`, "5/3")
	assertTaskBoardRows(t, conn, `SELECT namespace FROM events`, "webhook/calendar")
	assertTaskBoardRows(t, conn, `SELECT namespace FROM task_objects WHERE namespace='webhook/calendar'`, "webhook/calendar")
}
