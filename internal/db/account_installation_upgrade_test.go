package db_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUserKeepsDraftAccountDataAfterInstallationUpgrade(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"initial admin", "disabled member"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "control.sqlite")
			conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			files := migrationFS(t, func(string) bool { return true })
			const previous = 20261228200019
			const latest = 20261228200020
			p, err := goose.NewProvider(goose.DialectSQLite3, conn, files)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.UpTo(ctx, previous); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.ExecContext(ctx, `
				INSERT INTO bots (id,name,model_provider,model_id,created_at)
				VALUES ('default','Original Bot','','',1);
				INSERT INTO access_token (id,token) VALUES (1,'test-installation-token');
			`); err != nil {
				t.Fatal(err)
			}
			if name == "disabled member" {
				if _, err := conn.ExecContext(ctx, `
					INSERT INTO user_tokens (digest,user_id,created_at) VALUES (zeroblob(32),'owner',1);
					INSERT INTO users (id,name,role,default_bot_id,created_at,disabled_at)
					VALUES ('m','Member','user','m',2,3);
				`); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := p.UpTo(ctx, latest); err != nil {
				t.Fatal(err)
			}
			assertTaskBoardRows(t, conn, "SELECT name FROM sqlite_schema WHERE name='account_enrollment'")
			assertTaskBoardRows(t, conn, "SELECT runtime_id FROM bot_workspaces WHERE user_id='owner' AND bot_id='default'", "default")
			assertTaskBoardRows(t, conn, "SELECT name FROM bots WHERE id='default'", "Original Bot")
			if name == "initial admin" {
				if _, err := conn.ExecContext(ctx, "INSERT INTO user_tokens(digest,user_id,created_at) VALUES (zeroblob(32),'owner',1)"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := conn.ExecContext(ctx, `
				INSERT INTO bots (id,name,model_provider,model_id,created_at)
				VALUES ('default','Original Bot','','',1) ON CONFLICT(id) DO NOTHING;
			`); err == nil || !strings.Contains(err.Error(), "account-aware server") {
				t.Fatalf("older server startup: %v", err)
			}
			_, err = p.DownTo(ctx, previous)
			if name == "disabled member" {
				if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
					t.Fatalf("downgrade with disabled member: %v", err)
				}
				assertTaskBoardRows(t, conn, "SELECT user_id FROM user_tokens", "owner")
				assertTaskBoardRows(t, conn, "SELECT name FROM users WHERE disabled_at IS NOT NULL", "Member")
			} else {
				if err != nil {
					t.Fatal(err)
				}
				assertTaskBoardRows(t, conn, "SELECT token FROM access_token", "test-installation-token")
			}
			assertTaskBoardRows(t, conn, "PRAGMA integrity_check", "ok")
			assertTaskBoardRows(t, conn, "SELECT * FROM pragma_foreign_key_check")
		})
	}
}
