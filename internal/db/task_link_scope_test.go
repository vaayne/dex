package db_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/db"
)

func TestTaskDeliveryRejectsForeignSessionAndSubmission(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id,name,model_provider,model_id,owner_id,created_at)
		  VALUES ('shared','Shared','','','owner',1);
		INSERT INTO users (id,name,role,default_bot_id,created_at)
		  VALUES ('member','Member','user','shared',1);
		INSERT INTO sessions (id,bot_id,user_id,channel_key,created_at)
		  VALUES (11,'shared','owner','main',1),(21,'shared','member','main',1);
		INSERT INTO tasks (id,number,assignee_bot_id,user_id,title,created_at,updated_at)
		  VALUES ('member-task',1,'shared','member','Member Task',1,1);
		INSERT INTO submissions (user_id, id,session_id,content,status,created_at)
		  VALUES ('owner', 'owner-in',11,'owner message','pending',1),('member', 'member-in',21,'member message','pending',1);
	`); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name      string
		statement string
		rejected  string
	}{
		{"delivery", "UPDATE tasks SET responsible_session_id=11 WHERE id='member-task'", "Task delivery requires its original user"},
		{"related Session", "INSERT INTO task_sessions (task_id,session_id,linked_at,user_id) VALUES ('member-task',11,1,'member')", "FOREIGN KEY constraint failed"},
		{"wrong Task user", "INSERT INTO task_sessions (task_id,session_id,linked_at,user_id) VALUES ('member-task',11,1,'owner')", "FOREIGN KEY constraint failed"},
		{"input", "INSERT INTO task_inputs (submission_id,task_id,generation,user_id) VALUES ('owner-in','member-task',1,'member')", "Task input requires its user"},
		{"wrong input Task user", "INSERT INTO task_inputs (submission_id,task_id,generation,user_id) VALUES ('owner-in','member-task',1,'owner')", "FOREIGN KEY constraint failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := conn.ExecContext(ctx, test.statement); err == nil || !strings.Contains(err.Error(), test.rejected) {
				t.Fatalf("cross-user relation must be rejected: %v", err)
			}
		})
	}

	if _, err := conn.ExecContext(ctx, `
		UPDATE tasks SET responsible_session_id=21 WHERE id='member-task';
		INSERT INTO task_sessions (task_id,session_id,linked_at,user_id) VALUES ('member-task',21,1,'member');
		INSERT INTO task_inputs (submission_id,task_id,generation,user_id) VALUES ('member-in','member-task',1,'member');
		UPDATE task_inputs SET generation=2 WHERE submission_id='member-in';
	`); err != nil {
		t.Fatalf("valid ownership prevents neither delivery nor recovery: %v", err)
	}
}
