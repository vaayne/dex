package db_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUserKeepsEventHistoryAndCannotDowngradeAnEnrolledDatabase(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"single user", "enrolled"} {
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
			const before = 20261229100015
			const after = 20261229100016
			if _, err := p.UpTo(ctx, before); err != nil {
				t.Fatal(err)
			}
			user := "owner"
			if name == "enrolled" {
				user = "member"
				if _, err := conn.ExecContext(ctx, `
					INSERT INTO account_enrollment (id) VALUES (1);
					INSERT INTO users (id,name,role,default_bot_id,created_at) VALUES ('member','Member','user','bot',1);
				`); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := conn.ExecContext(ctx, `
				INSERT INTO bots (id,name,model_provider,model_id,created_at) VALUES ('bot','Bot','','',1);
				INSERT INTO plugins (name,enabled) VALUES ('webhook',1);
				INSERT INTO event_subscriptions (id,plugin_name,name,enabled,config,bot_id,mode,interval_seconds)
				  VALUES ('subscription','webhook','Existing subscription',1,'{}','bot','collect',0);
				INSERT INTO sessions (id,bot_id,channel_key,created_at,title,user_id)
				  VALUES ((SELECT last_id+1 FROM session_id_watermark WHERE id=1),'bot','event:subscription',1,'Existing subscription',?);
				INSERT INTO events (id,subscription_id,namespace,change_key,event_type,objects,revision,content,source_url,occurred_at,received_at,disposition)
				  VALUES ('delivery','subscription','source:subscription','change','test.changed','[]','','Existing history','',2,2,'unmatched');
				INSERT INTO event_holds (event_id,held_at) VALUES ('delivery',2);
			`, user); err != nil {
				t.Fatal(err)
			}
			if _, err := p.UpTo(ctx, after); err != nil {
				t.Fatal(err)
			}
			assertTaskBoardRows(t, conn, `SELECT json_array(user_id, account_grant, name) FROM event_subscriptions`, `["`+user+`","","Existing subscription"]`)
			assertTaskBoardRows(t, conn, `SELECT json_array(e.user_id, e.account_grant, e.content) FROM events e JOIN event_holds h ON e.id=h.event_id`, `["`+user+`","","Existing history"]`)
			_, err = p.DownTo(ctx, before)
			if name == "enrolled" {
				if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
					t.Fatalf("enrolled downgrade: %v", err)
				}
				assertTaskBoardRows(t, conn, `SELECT user_id FROM events WHERE id = 'delivery'`, user)
			} else {
				if err != nil {
					t.Fatal(err)
				}
				assertTaskBoardRows(t, conn, `SELECT name FROM pragma_table_info('event_subscriptions') WHERE name = 'account_grant'`)
				assertTaskBoardRows(t, conn, `SELECT content FROM events WHERE id = 'delivery'`, "Existing history")
			}
			assertTaskBoardRows(t, conn, `SELECT * FROM pragma_foreign_key_check`)
		})
	}
}
