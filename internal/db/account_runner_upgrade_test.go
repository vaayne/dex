package db_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUserCannotDowngradeRunnerLocationsAfterAccountEnrollment(t *testing.T) {
	t.Parallel()
	for _, enrolled := range []bool{false, true} {
		name := "single user"
		if enrolled {
			name = "enrolled"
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
			const before = 20261227214500
			const after = 20261227233000
			if _, err := p.UpTo(ctx, before); err != nil {
				t.Fatal(err)
			}
			if enrolled {
				if _, err := conn.ExecContext(ctx, "INSERT INTO account_enrollment (id) VALUES (1)"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := p.UpTo(ctx, after); err != nil {
				t.Fatal(err)
			}
			_, err = p.DownTo(ctx, before)
			if enrolled {
				if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
					t.Fatalf("enrolled downgrade: %v", err)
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
