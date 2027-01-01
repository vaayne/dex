package db

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestDeleteBotExecutionOwnership(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, err := Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := c.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO bots(id,name,model_provider,model_id,created_at)
 VALUES ('source','Source','','',0),('ordinary','Ordinary','','',0);
 INSERT OR IGNORE INTO bots(id,name,model_provider,model_id,created_at) VALUES ('coordinator','Coordinator','','',0);
 BEGIN;
 INSERT INTO sessions(id,bot_id,channel_key,project_id,created_at)
 VALUES (101,'coordinator','project:p','p',0);
 INSERT INTO projects(id,name,main_session_id,creation_hash,created_at,updated_at)
 VALUES ('p','Project',101,x'00',0,0);
 COMMIT;`)
	for i, id := range []string{"source", "ordinary"} {
		n := i * 10
		exec(`INSERT INTO exec_record_ids VALUES (?,'conversation'),(?,'entry'),(?,'task'),(?,'submission'),(?,'document')`, n+2, n+3, n+4, n+5, n+6)
		exec(`INSERT INTO conversation_owners VALUES (?,?,0)`, n+2, id)
		exec(`INSERT INTO exec_conversations(id,record) VALUES (?,'{}')`, n+2)
		exec(`INSERT INTO exec_entries(id,conversation_id,commit_seq,record) VALUES (?,?,1,'{}')`, n+3, n+2)
		exec(`INSERT INTO exec_tasks VALUES (?,?,'test','terminal',0,0,'{}')`, n+4, n+2)
		exec(`INSERT INTO exec_submissions(id,conversation_id,status,record) VALUES (?,?,'done','{}')`, n+5, n+2)
		exec(`INSERT INTO exec_documents VALUES (?,'test',0,'key','conversation',?,0,NULL,'{}')`, n+6, n+2)
		exec(`INSERT INTO exec_document_revisions VALUES (?,1,'base',1,'{}')`, n+6)
	}
	exec(`INSERT INTO project_storage(storage_key,project_id) VALUES ('source','p')`)
	exec(`DELETE FROM bots WHERE id IN ('source','ordinary')`)
	var retained string
	if err := c.QueryRowContext(ctx, `SELECT group_concat(id) FROM execution_profiles WHERE id IN ('source','ordinary')`).Scan(&retained); err != nil || retained != "source" {
		t.Fatalf("retained profiles %q: %v", retained, err)
	}
	for i, table := range []string{"exec_conversations", "exec_entries", "exec_tasks", "exec_submissions", "exec_documents", "exec_document_revisions"} {
		column := "id"
		if table == "exec_document_revisions" {
			column = "document_id"
		}
		var count, id int
		if err := c.QueryRowContext(ctx, "SELECT count(*),min("+column+") FROM "+table).Scan(&count, &id); err != nil {
			t.Fatal(err)
		}
		if count != 2 || id != min(i+2, 6) {
			t.Errorf("%s count=%d id=%d", table, count, id)
		}
	}
	if _, err := c.ExecContext(ctx, `INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES ('source','New','','',0)`); err == nil {
		t.Fatal("reused converted storage key")
	}

	// A rollback to a version without Project storage must never expose
	// the private profile as a public Bot or orphan its execution history.
	dir, err := fs.Sub(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, c, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.DownTo(ctx, 20270101000000); err == nil || !strings.Contains(err.Error(), "project_conversion_requires_current_schema") {
		t.Fatalf("expected a downgrade guard for retained profiles, got %v", err)
	}
	var public int
	if err := c.QueryRowContext(ctx, "SELECT count(*) FROM bots WHERE id='source'").Scan(&public); err != nil || public != 0 {
		t.Fatalf("public identities after rollback: %d %v", public, err)
	}
}
