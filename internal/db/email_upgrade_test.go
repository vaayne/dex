package db_test

import (
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/vaayne/dex/internal/db"
)

func TestUserKeepsSavedEmailWhenThePluginTakesOverMigrations(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	// Given the previous binary's single Goose history with a saved message.
	const name = "20261225113542_email_messages.sql"
	dir := os.DirFS("../../plugins/email/migrations")
	data, err := fs.ReadFile(dir, name)
	if err != nil {
		t.Fatal(err)
	}
	legacy := migrationFS(t, func(string) bool { return true })
	legacy[name] = &fstest.MapFile{Data: data}
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	if err := db.Migrate(ctx, old, legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(ctx, `
		INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot', 'Bot', '', '', 1);
		INSERT INTO plugins (name, enabled) VALUES ('email', 0);
		INSERT INTO event_subscriptions (id,plugin_name,name,enabled,config,bot_id,poll_cursor)
		VALUES ('box','email','Inbox',1,'{}','bot','{"Last":9}');
		INSERT INTO email_messages VALUES ('box','1:9',1,'','','','subject','saved',0);
	`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	// When the host opens core storage and registers Email on two starts.
	for range 2 {
		conn, err := db.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		if err := db.Migrate(ctx, conn, dir); err != nil {
			t.Fatal(err)
		}
		// Then the disabled plugin retains its archive and cursor without a second migration.
		assertTaskBoardRows(t, conn, `SELECT body || ':' || poll_cursor FROM email_messages m JOIN event_subscriptions s ON s.id=m.account`, `saved:{"Last":9}`)
		assertTaskBoardRows(t, conn, `SELECT count(*) FROM goose_db_version WHERE version_id=20261225113542`, "1")
		assertTaskBoardRows(t, conn, `PRAGMA foreign_key_check`)
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
