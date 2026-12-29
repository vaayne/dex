package db_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUserCannotDowngradeRunnerLocationsWithAnotherAccount(t *testing.T) {
	t.Parallel()
	for _, anotherAccount := range []bool{false, true} {
		name := "single user"
		if anotherAccount {
			name = "disabled second account"
		}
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
			const before = 20261229100017
			const after = 20261229100018
			if _, err := p.UpTo(ctx, before); err != nil {
				t.Fatal(err)
			}
			if anotherAccount {
				if _, err := conn.ExecContext(ctx, "INSERT INTO users (id,name,role,default_bot_id,created_at,disabled_at) VALUES ('member','Member','user','default',1,2)"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := p.UpTo(ctx, after); err != nil {
				t.Fatal(err)
			}
			_, err = p.DownTo(ctx, before)
			if anotherAccount {
				if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
					t.Fatalf("downgrade with disabled second account: %v", err)
				}
				assertTaskBoardRows(t, conn, "SELECT name FROM sqlite_schema WHERE name IN ('account_runner_workspaces', 'account_session_runner_bindings') ORDER BY name", "account_runner_workspaces", "account_session_runner_bindings")
			} else {
				if err != nil {
					t.Fatal(err)
				}
				assertTaskBoardRows(t, conn, "SELECT name FROM sqlite_schema WHERE name IN ('account_runner_workspaces', 'account_session_runner_bindings') ORDER BY name")
			}
			assertTaskBoardRows(t, conn, "SELECT * FROM pragma_foreign_key_check")
		})
	}
}
