package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
)

func TestUserKeepsToolGrantsAcrossUpgrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	// Given an existing default Bot and a second Bot with one explicit grant.
	if _, err := provider.UpTo(ctx, 20261230102812); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
 INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES('default','Default','faux','echo',1),('b','B','faux','echo',1);
 INSERT INTO providers(id,name,api,created_at) VALUES('desk','Local','openai-responses',1);
 INSERT INTO bot_tool_models VALUES('b','decision','desk','gpt-6-luna','decision','grant');
 `); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	// When the owner upgrades and enables a global model.
	upgraded, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	if _, err := upgraded.ExecContext(ctx, `INSERT INTO bot_tool_models VALUES('','decision','desk','gpt-6-luna','decision','global')`); err != nil {
		t.Fatal(err)
	}
	// Then only the existing grant survives. All seven other slots stay off.
	var ok bool
	if err := upgraded.QueryRowContext(ctx, `SELECT count(*)=8 AND sum(capability='off')=7 AND
 sum(bot_id='b' AND slot='decision' AND revision='grant')=1 FROM bot_tool_models WHERE bot_id<>''`).Scan(&ok); err != nil || !ok {
		t.Fatal("unexpected grants after upgrade", err)
	}
}
