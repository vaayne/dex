package app_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/app"
)

func TestUserUpgradesUnifiedExecutionOwnerOnStartup(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	data := t.TempDir()
	path := filepath.Join(data, "control.sqlite")
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, os.DirFS("../db/migrations"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 20261231100000); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES ('alpha','Alpha','faux','echo',1)`,
		`INSERT INTO sessions(id,bot_id,channel_key,execution_id,created_at) VALUES (1,'alpha','chat:alpha-main',10,1)`,
		`INSERT INTO exec_record_ids(id,bot_id,record_type) VALUES (10,'alpha','conversation'),(30,'alpha','document')`,
		`INSERT INTO exec_conversations(id,record) VALUES (10,'{"id":10}')`,
		`INSERT INTO exec_documents(id,kind,family,key_value,scope_kind,owner_id,created_at,retired_at,record)
		 VALUES (30,'dex.compact.receipt',1,'same','session',0,1,NULL,'{"id":30,"kind":"dex.compact.receipt","key":"same","scope":{"kind":"session"}}')`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	a, err := app.Start(ctx, app.Config{
		DataDir:   data,
		Home:      t.TempDir(),
		ToolEnv:   map[string]string{"PATH": os.Getenv("PATH")},
		FakeModel: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	conn, err = sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	var version, col, owner, triggers, indexes int
	var keyValue string
	if err := conn.QueryRowContext(ctx, `SELECT version FROM durable_schema WHERE singleton=1`).Scan(&version); err != nil || version != 5 {
		t.Fatalf("schema version = %d, %v", version, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('exec_record_ids') WHERE name='bot_id'`).Scan(&col); err != nil || col != 0 {
		t.Fatalf("legacy bot_id column count = %d, %v", col, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM conversation_owners WHERE conversation_id=10 AND bot_id='alpha'`).Scan(&owner); err != nil || owner != 1 {
		t.Fatalf("conversation owner count = %d, %v", owner, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT key_value FROM exec_documents WHERE id=30`).Scan(&keyValue); err != nil || keyValue != "5:alphasame" {
		t.Fatalf("receipt key = %q, %v", keyValue, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE name='delete_bot_execution' AND type='trigger'`).Scan(&triggers); err != nil || triggers != 0 {
		t.Fatalf("retired trigger count = %d, %v", triggers, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE name='exec_record_ids_bot' AND type='index'`).Scan(&indexes); err != nil || indexes != 0 {
		t.Fatalf("retired index count = %d, %v", indexes, err)
	}
}
