package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestOwnerKeepsPluginSourcesWhenPollStateIsAddedAndRemoved(t *testing.T) {
	t.Parallel()
	// Given a database with a JS plugin Source from before poll support.
	path := filepath.Join(t.TempDir(), "control.sqlite")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, raw, migrationFS(t, func(name string) bool { return name <= "20261129083804_plugin_poll.sql" }))
	if err != nil {
		t.Fatal(err)
	}
	const before = 20261129053255
	if _, err := provider.UpTo(t.Context(), before); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(t.Context(), `
		INSERT INTO plugins (name, package, digest, manifest) VALUES ('feed', x'00', 'digest', '{}');
		INSERT INTO plugin_sources (id, plugin_name, name, enabled, config, hold_unmatched) VALUES ('s1', 'feed', 'Feed', 1, '{}', 0);`); err != nil {
		t.Fatal(err)
	}

	// When the poll migration runs, the Source stays and has no cursor.
	if _, err := provider.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	var cursor, polled sql.NullString
	if err := raw.QueryRowContext(t.Context(), "SELECT poll_cursor, polled_at FROM plugin_sources WHERE id = 's1'").Scan(&cursor, &polled); err != nil || cursor.Valid || polled.Valid {
		t.Fatalf("an existing Source must start without poll state: %v %v %v", cursor, polled, err)
	}
	if _, err := raw.ExecContext(t.Context(), "UPDATE plugin_sources SET poll_cursor = 'not json' WHERE id = 's1'"); err == nil {
		t.Fatal("a cursor must be JSON")
	}
	if _, err := raw.ExecContext(t.Context(), `UPDATE plugin_sources SET poll_cursor = '{"page":2}', polled_at = 1 WHERE id = 's1'`); err != nil {
		t.Fatal(err)
	}

	// Then a rollback removes only the poll state.
	if _, err := provider.DownTo(t.Context(), before); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	var name string
	if err := raw.QueryRowContext(t.Context(), "SELECT name FROM plugin_sources WHERE id = 's1'").Scan(&name); err != nil || name != "Feed" {
		t.Fatalf("the rollback must keep the Source: %q %v", name, err)
	}
}
