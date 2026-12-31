package db

import (
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUserAutomationNotificationUpgradeDefaultsOffAndIsAgentScoped(t *testing.T) {
	t.Parallel()
	// Given a routine created before notification routing existed.
	path := filepath.Join(t.TempDir(), "control.sqlite")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := fs.Sub(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, old, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.UpTo(t.Context(), 20261103092655); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO agents (id,name,model_provider,model_id,created_at) VALUES ('a','A','faux','echo',1),('b','B','faux','echo',1)`,
		`INSERT INTO automations (id,agent_id,name,prompt,schedule,time_zone,session,enabled,created_at,updated_at) VALUES ('r','a','R','p','{}','UTC','reuse',1,1,1)`,
	} {
		if _, err = old.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	// When the database is upgraded, existing routines remain off.
	conn, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	var route string
	if err = conn.QueryRowContext(t.Context(), `SELECT notification_route FROM automations WHERE id='r'`).Scan(&route); err != nil {
		t.Fatal(err)
	}
	if route != "none" {
		t.Fatalf("old automation route = %q, want none", route)
	}
	// A target explicitly authorized for one bot cannot be selected by another.
	if _, err = conn.ExecContext(t.Context(), `INSERT INTO sessions (id,bot_id,channel_key,created_at) SELECT last_id+1,'b','main',1 FROM session_id_watermark;
  INSERT INTO channels(id,platform,target_session_id) VALUES ('b','feishu',last_insert_rowid());
  INSERT INTO feishu_settings (channel_id,app_id,app_secret,brand,owner_id) VALUES ('b','app','secret','feishu','owner')`); err != nil {
		t.Fatal(err)
	}
	if _, err = conn.ExecContext(t.Context(), `UPDATE automations SET notification_route='target', notification_target='app/feishu:owner' WHERE id='r'`); err == nil {
		t.Fatal("accepted another bot's target")
	}
}

func TestUserRevokingAChannelPermanentlyRejectsPendingNotifications(t *testing.T) {
	t.Parallel()
	// Given an authorized destination with a queued result.
	conn, err := Open(t.Context(), filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	for _, stmt := range []string{
		`INSERT INTO bots (id,name,model_provider,model_id,created_at) VALUES ('a','A','faux','echo',1)`,
		`INSERT INTO sessions (id,bot_id,channel_key,created_at) VALUES (1,'a','main',1)`,
		`INSERT INTO channels(id,platform,target_session_id) VALUES ('a','telegram',1)`,
		`INSERT INTO telegram_settings (channel_id,token,allowed_users) VALUES ('a','123:secret','42')`,
		`INSERT INTO automations (id,bot_id,name,prompt,schedule,time_zone,session,enabled,created_at,updated_at,notification_route,notification_target) VALUES ('r','a','R','p','{}','UTC','reuse',1,1,1,'target','123/telegram:42')`,
		`INSERT INTO outbox_messages (id,event_id,bot_id,channel_id,session_id,kind,peer,channel_context,body,created_at) VALUES ('result','run','a','a',1,'automation','telegram:42','{"channelId":"a","targetId":1,"bindingVersion":1,"accountId":"123"}','text',1)`,
	} {
		if _, err = conn.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	// When the owner removes the recipient and later reauthorizes the same ID.
	if _, err = conn.ExecContext(t.Context(), `UPDATE telegram_settings SET allowed_users='' WHERE channel_id='a'`); err != nil {
		t.Fatal(err)
	}
	if _, err = conn.ExecContext(t.Context(), `UPDATE telegram_settings SET allowed_users='42' WHERE channel_id='a'`); err != nil {
		t.Fatal(err)
	}
	// Then the saved target is cleared and the pending result stays failed.
	var status, route string
	var target sql.NullString
	if err = conn.QueryRowContext(t.Context(), `SELECT status FROM outbox_messages WHERE id='result'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if err = conn.QueryRowContext(t.Context(), `SELECT notification_route, notification_target FROM automations WHERE id='r'`).Scan(&route, &target); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || route != "none" || target.Valid {
		t.Fatalf("status=%s route=%s target=%+v", status, route, target)
	}
}
