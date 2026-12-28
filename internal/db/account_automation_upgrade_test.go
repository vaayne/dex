package db_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUserKeepsAutomationHistoryAndCannotDowngradeWithAnotherAccount(t *testing.T) {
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
			const before = 20261228160014
			const after = 20261228160015
			if _, err := p.UpTo(ctx, before); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.ExecContext(ctx, `
				INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot', 'Bot', '', '', 1);
				INSERT INTO automations (id, bot_id, name, prompt, schedule, time_zone, enabled, created_at, updated_at, user_id)
				VALUES ('automation', 'bot', 'Existing automation', 'Check', '{}', 'UTC', 1, 1, 1, 'owner');
				INSERT INTO automation_runs (id, automation_id, status, created_at, outcome, summary)
				VALUES ('run', 'automation', 'started', 2, 'changed', 'Existing result');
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
			assertTaskBoardRows(t, conn, `SELECT json_array(user_id, account_grant, name) FROM automations`, `["owner","","Existing automation"]`)
			assertTaskBoardRows(t, conn, `SELECT json_array(id, summary, account_grant) FROM automation_runs`, `["run","Existing result",""]`)
			_, err = p.DownTo(ctx, before)
			if name == "disabled second account" {
				if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
					t.Fatalf("downgrade with disabled second account: %v", err)
				}
				assertTaskBoardRows(t, conn, `SELECT json_array(id, summary, account_grant) FROM automation_runs`, `["run","Existing result",""]`)
			} else {
				if err != nil {
					t.Fatal(err)
				}
				assertTaskBoardRows(t, conn, `SELECT name FROM pragma_table_info('automations') WHERE name = 'account_grant'`)
				assertTaskBoardRows(t, conn, `SELECT json_array(id, summary) FROM automation_runs`, `["run","Existing result"]`)
			}
			assertTaskBoardRows(t, conn, `SELECT * FROM pragma_foreign_key_check`)
		})
	}
}
