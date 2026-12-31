package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
)

func TestUserKeepsUnassignedHistoryAcrossProjectUpgrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 20261229120000); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
 INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES('b','Coordinator','faux','echo',1);
 UPDATE bots SET cwd='/legacy' WHERE id='b';
 INSERT INTO telegram_settings(bot_id,token,allowed_users) VALUES('b','fixture','42');
 INSERT INTO sessions(id,bot_id,channel_key,execution_id,created_at,cwd) VALUES(41,'b','chat:automation',7,1,'/work');
 INSERT INTO submissions(id,session_id,content,status,source,created_at) VALUES('history',41,'hello','done','user',1);
 INSERT INTO task_numbers(number) VALUES(1);
 INSERT INTO tasks(id,assignee_bot_id,title,status,number,created_at,updated_at) VALUES('task','b','Coordinator','ready',1,1,1);
 INSERT INTO automations(id,bot_id,name,prompt,schedule,time_zone,enabled,created_at,updated_at,cwd) VALUES('auto','b','Coordinator','check','{}' ,'UTC',1,1,1,'');
 INSERT INTO automation_runs(id,automation_id,status,created_at,session_id) VALUES('run','auto','started',1,41);
 `); err != nil {
		t.Fatal(err)
	}
	// Reach unified v4 schema, then link the legacy session to its native conversation
	// before the v5 ownership migration validates execution references.
	if _, err := provider.UpTo(ctx, 20261231100000); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO exec_record_ids(id,bot_id,record_type) VALUES (7,'b','conversation');
		INSERT INTO exec_conversations(id,owner_conversation_id,owner_task_id,record) VALUES (7,NULL,NULL,'{"id":7}');
	`); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	var ok bool
	if err := reopened.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM bots b JOIN channel_destinations d ON d.bot_id=b.id AND d.target_session_id>41
 JOIN telegram_settings c ON c.channel_id=d.id
 JOIN sessions s ON s.bot_id=b.id JOIN submissions h ON h.session_id=s.id
 JOIN tasks t ON t.assignee_bot_id=b.id JOIN automations a ON a.bot_id=b.id
 JOIN automation_runs r ON r.automation_id=a.id AND r.session_id=s.id
 WHERE b.id='b' AND b.name='Coordinator' AND b.model_id='echo' AND c.allowed_users='42'
 AND s.id=41 AND s.execution_id=7 AND h.id='history' AND h.content='hello'
 AND t.id='task' AND t.number=1 AND a.id='auto' AND r.id='run' AND a.schedule='{}'
 AND a.cwd='/legacy' AND s.cwd='/work' AND a.runner_id='local' AND s.runner_id='local' AND s.project_id IS NULL AND t.project_id IS NULL AND a.project_id IS NULL
 AND NOT EXISTS(SELECT 1 FROM projects) AND NOT EXISTS(SELECT 1 FROM bots WHERE id='coordinator')
 AND NOT EXISTS(SELECT 1 FROM pragma_foreign_key_check)
 AND (SELECT integrity_check FROM pragma_integrity_check)='ok')`).Scan(&ok); err != nil || !ok {
		t.Fatalf("upgrade lost data or integrity: %v, %v", ok, err)
	}
}

// Project identity must survive attempts to replace its Main with another Session.
func TestUserCannotReplaceProjectMain(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.ExecContext(ctx, `
 INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES('coordinator','Coordinator','','',1);
 INSERT INTO sessions(id,bot_id,channel_key,created_at) VALUES(1,'coordinator','main',1);
 BEGIN;
 INSERT INTO sessions(id,bot_id,channel_key,project_id,created_at) VALUES(2,'coordinator','project:a','a',1),(3,'coordinator','project:b','b',1);
 INSERT INTO projects(id,name,main_session_id,creation_hash,created_at,updated_at) VALUES('a','same',2,x'00',1,1),('b','same',3,x'00',1,1);
 COMMIT;
 INSERT INTO sessions(id,bot_id,channel_key,project_id,parent_id,created_at) VALUES(4,'coordinator','chat:child','a',2,1);
 `); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"UPDATE projects SET main_session_id=1 WHERE id='a'",
		"UPDATE projects SET main_session_id=3 WHERE id='a'",
		"UPDATE projects SET main_session_id=4 WHERE id='a'",
		"UPDATE sessions SET parent_id=1 WHERE id=2",
		"UPDATE sessions SET forked_from=1 WHERE id=2",
		"UPDATE sessions SET project_id='a' WHERE id=1",
		"DELETE FROM sessions WHERE id=2",
	} {
		if _, err := conn.ExecContext(ctx, stmt); err == nil {
			t.Fatal(stmt)
		}
	}
}
