package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestOwnerKeepsPluginsWhenHookStateIsAddedAndRemoved(t *testing.T) {
	t.Parallel()
	// Given a database with a JS plugin and Task history from before Hook support.
	path := filepath.Join(t.TempDir(), "control.sqlite")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, raw, migrationFS(t, func(name string) bool { return name <= "20261129140000_plugin_hooks.sql" }))
	if err != nil {
		t.Fatal(err)
	}
	const before = 20261129120000
	if _, err := provider.UpTo(t.Context(), before); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(t.Context(), `
		INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot', 'Bot', '', '', 1);
		INSERT INTO tasks (id, assignee_bot_id, title, number, created_at, updated_at) VALUES ('task', 'bot', 'Ship', 1, 1, 1);
		INSERT INTO task_entries (task_id, seq, kind, trust, content, created_at) VALUES
			('task', 1, 'note', 'owner', 'one', 1), ('task', 2, 'note', 'owner', 'two', 2);
		INSERT INTO plugins (name, package, digest, manifest, enabled) VALUES ('feed', x'00', 'digest', '{}', 1);`); err != nil {
		t.Fatal(err)
	}

	// When the Hook migration runs, the plugin has no Hook start yet. Its Hook starts at the first
	// enable or update with a Hook, not in the Task history.
	if _, err := provider.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	var cursor sql.NullInt64
	var failures int64
	var lastError string
	if err := raw.QueryRowContext(t.Context(), "SELECT hook_cursor, hook_failures, hook_error FROM plugins WHERE name = 'feed'").Scan(&cursor, &failures, &lastError); err != nil {
		t.Fatal(err)
	}
	if cursor.Valid || failures != 0 || lastError != "" {
		t.Fatalf("an existing plugin must have no Hook start: cursor %v, %d failures, %q", cursor, failures, lastError)
	}

	// Then a rollback removes only the Hook state.
	if _, err := provider.DownTo(t.Context(), before); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	var enabled bool
	if err := raw.QueryRowContext(t.Context(), "SELECT enabled FROM plugins WHERE name = 'feed'").Scan(&enabled); err != nil || !enabled {
		t.Fatalf("the rollback must keep the plugin: %v %v", enabled, err)
	}
}
