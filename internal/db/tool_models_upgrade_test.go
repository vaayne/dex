package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserKeepsToolModelsOffAfterUpgrade(t *testing.T) {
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
	// Given an existing default Bot and a second Bot before tool settings exist.
	if _, err := provider.UpTo(ctx, 20261230050000); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
 INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES('default','Default','faux','echo',1),('b','B','faux','echo',1);
 `); err != nil {
		t.Fatal(err)
	}

	// When the owner upgrades, rolls back and upgrades again.
	if _, err := provider.UpTo(ctx, 20261230102812); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Down(ctx); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	// Then the global settings start off. Neither Bot inherits future global choices.
	q := sqlc.New(upgraded)
	if rows, err := q.ListToolModels(ctx, ""); err != nil || len(rows) != 0 {
		t.Fatal("expected no global grants", rows, err)
	}
	for _, slot := range []string{"decision", "image", "transcription", "synthesis"} {
		ids, err := q.ListInheritingBots(ctx, slot)
		if err != nil || len(ids) != 0 {
			t.Fatal(slot, ids, err)
		}
	}
}
