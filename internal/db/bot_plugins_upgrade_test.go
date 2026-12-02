package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestOwnerBotPluginChoicesFollowTheBotAndThePlugin(t *testing.T) {
	t.Parallel()
	// Given a database before Bot plugin choices, with a Bot and an installed plugin.
	path := filepath.Join(t.TempDir(), "control.sqlite")
	raw, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, raw, migrationFS(t, func(name string) bool { return name <= "20261129120000_bot_plugins.sql" }))
	if err != nil {
		t.Fatal(err)
	}
	const before = 20261129083804
	if _, err := provider.UpTo(t.Context(), before); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(t.Context(), `
		INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('alpha', 'Alpha', '', '', 1), ('beta', 'Beta', '', '', 1);
		INSERT INTO plugins (name, package, digest, manifest) VALUES ('notes', x'00', 'digest', '{}'), ('feed', x'00', 'digest', '{}');`); err != nil {
		t.Fatal(err)
	}

	// When the migration runs, each Bot can select plugins.
	if _, err := provider.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(t.Context(), `INSERT INTO bot_plugins (bot_id, plugin_name) VALUES ('alpha', 'notes'), ('alpha', 'feed'), ('beta', 'notes')`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(t.Context(), `INSERT INTO bot_plugins (bot_id, plugin_name) VALUES ('alpha', 'missing')`); err == nil {
		t.Fatal("a choice must name an installed plugin")
	}

	// Then deleting a plugin or a Bot removes only its choices.
	if _, err := raw.ExecContext(t.Context(), `DELETE FROM plugins WHERE name = 'feed'; DELETE FROM bots WHERE id = 'beta'`); err != nil {
		t.Fatal(err)
	}
	var left string
	if err := raw.QueryRowContext(t.Context(), "SELECT group_concat(bot_id || ':' || plugin_name) FROM bot_plugins").Scan(&left); err != nil || left != "alpha:notes" {
		t.Fatalf("want only alpha:notes, got %q %v", left, err)
	}
	if _, err := provider.DownTo(t.Context(), before); err != nil {
		t.Fatalf("rollback: %v", err)
	}
}
