package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserUpgradeKeepsTaskReceiptAndScopesDuplicateSources(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, old, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 20261228160012); err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(ctx, `
		INSERT INTO bots (id,name,model_provider,model_id,owner_id,created_at)
		  VALUES ('shared','Shared','','','owner',1);
		INSERT INTO users (id,name,role,default_bot_id,created_at)
		  VALUES ('member','Member','user','shared',1);
		INSERT INTO sessions (id,bot_id,user_id,channel_key,created_at)
		  VALUES (11,'shared','owner','fixture',1),(21,'shared','member','fixture',1);
		INSERT INTO tasks (id,number,assignee_bot_id,user_id,title,created_at,updated_at)
		  VALUES ('receipt-task',1,'shared','owner','Receipt task',1,1);
		INSERT INTO submissions (rowid,id,session_id,content,status,created_at,source_key)
		  VALUES (19,'prior-receipt',11,'Saved','done',1,'same-source');
		INSERT INTO task_inputs (submission_id,task_id,generation,user_id)
		  VALUES ('prior-receipt','receipt-task',3,'owner');
	`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	current, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = current.Close() })
	q := sqlc.New(current)
	member := sqlc.CreateSubmissionParams{
		ID: "member-input", SessionID: 21, Content: "Private", Source: "user", CreatedAt: 2,
		SourceKey: sql.NullString{String: "same-source", Valid: true},
	}
	if n, err := q.CreateSubmission(ctx, member); err != nil || n != 1 {
		t.Fatalf("member source collides with the existing owner receipt: rows=%d, err=%v", n, err)
	}
	member.ID = "member-replay"
	if n, err := q.CreateSubmission(ctx, member); err != nil || n != 0 {
		t.Fatalf("same-user replay stored a second receipt: rows=%d, err=%v", n, err)
	}

	assertTaskBoardRows(t, current, `SELECT json_array(s.rowid,s.id,s.user_id,s.content,i.task_id,i.generation)
		FROM submissions s JOIN task_inputs i ON i.submission_id=s.id`,
		`[19,"prior-receipt","owner","Saved","receipt-task",3]`)
	if _, err := current.ExecContext(ctx, `INSERT INTO task_inputs (submission_id,task_id,generation,user_id)
		VALUES ('member-input','receipt-task',3,'owner')`); err == nil {
		t.Fatal("foreign receipt became eligible for the upgraded Task")
	}
	assertTaskBoardRows(t, current, `SELECT json_array(user_id,id) FROM submissions WHERE source_key='same-source' ORDER BY user_id`,
		`["member","member-input"]`, `["owner","prior-receipt"]`)
}
