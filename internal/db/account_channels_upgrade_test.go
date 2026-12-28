package db_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUserKeepsChannelSettingsAcrossWorkspaceMigration(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"single user", "disabled second account"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "control.sqlite")+"?_pragma=foreign_keys(1)")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			p, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
			if err != nil {
				t.Fatal(err)
			}
			const before = 20261228160018
			const after = 20261228160019
			if _, err := p.UpTo(ctx, before); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.ExecContext(ctx, `
				INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('default', 'Dex', '', '', 1);
				INSERT INTO telegram_settings (bot_id, token, allowed_users) VALUES ('default', '123:fixture', '91');
				INSERT INTO channel_webhook_queue (bot_id, platform, account, event_id, received_at, payload)
				VALUES ('default', 'telegram', '123', '1', 1, x'7b7d');
			`); err != nil {
				t.Fatal(err)
			}
			if name == "disabled second account" {
				if _, err := conn.ExecContext(ctx, "INSERT INTO users (id,name,role,default_bot_id,created_at,disabled_at) VALUES ('member','Member','user','default',1,2)"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := p.UpTo(ctx, after); err != nil {
				t.Fatal(err)
			}
			check := func() {
				t.Helper()
				assertTaskBoardRows(t, conn, "SELECT id FROM configured_channel_addresses WHERE bot_id = 'default'", "123/telegram:91")
				assertTaskBoardRows(t, conn, "SELECT event_id FROM channel_webhook_queue WHERE bot_id = 'default'", "1")
				assertTaskBoardRows(t, conn, "SELECT * FROM pragma_foreign_key_check")
			}
			check()
			_, err = p.DownTo(ctx, before)
			if name == "disabled second account" {
				if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
					t.Fatalf("downgrade with disabled second account: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			check()
		})
	}
}
