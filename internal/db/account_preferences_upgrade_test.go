package db_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUserKeepsPersonalSettingsAndCannotDowngradeWithAnotherAccount(t *testing.T) {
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
			const before = 20261228160016
			const after = 20261228160020
			if _, err := p.UpTo(ctx, before); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.ExecContext(ctx, `
				UPDATE system_settings SET context_window=10000;
				UPDATE notification_settings SET quiet_hours_start='22:00', quiet_hours_end='07:00', quiet_hours_timezone='UTC';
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
			assertTaskBoardRows(t, conn, `SELECT json_array(user_id, context_window, quiet_hours_start) FROM account_preferences`, `["owner",10000,"22:00"]`)
			_, err = p.DownTo(ctx, before)
			if name == "disabled second account" {
				if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
					t.Fatalf("downgrade with disabled second account: %v", err)
				}
				assertTaskBoardRows(t, conn, `SELECT context_window FROM account_preferences`, "10000")
			} else {
				if err != nil {
					t.Fatal(err)
				}
				assertTaskBoardRows(t, conn, `SELECT name FROM sqlite_schema WHERE name = 'account_preferences'`)
			}
			assertTaskBoardRows(t, conn, `SELECT context_window FROM system_settings`, "10000")
			assertTaskBoardRows(t, conn, `SELECT * FROM pragma_foreign_key_check`)
		})
	}
}
