package db_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserKeepsBotModelSettingsAfterUpgrade(t *testing.T) {
	t.Parallel()
	// Given an installation with two saved levels.
	ctx, path := t.Context(), filepath.Join(t.TempDir(), "control.sqlite")
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.UpTo(ctx, 20261216120000); err != nil {
		t.Fatal(err)
	}
	if _, err = conn.ExecContext(ctx, `INSERT INTO bots(id,name,model_provider,model_id,thinking_level,runner_id,instructions,created_at)
 VALUES ('a','A','p','m','off','remote','shared',1),('b','B','p','m','high','','',2);
INSERT INTO sessions(id,bot_id,channel_key,created_at) VALUES(9,'a','main',1)`); err != nil {
		t.Fatal(err)
	}
	if err = conn.Close(); err != nil {
		t.Fatal(err)
	}
	// When Dex opens the old database and adds a Bot.
	upgraded, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	q := sqlc.New(upgraded)
	if err = q.CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: "fresh", Name: "Fresh"}); err != nil {
		t.Fatal(err)
	}
	// Then only the new Bot starts without a level.
	for id, want := range map[string]string{"a": "off", "b": "high", "fresh": ""} {
		var level string
		if err = upgraded.QueryRowContext(ctx, "SELECT thinking_level FROM bots WHERE id=?", id).Scan(&level); err != nil {
			t.Fatal(err)
		}
		if level != want {
			t.Fatalf("%s: level=%q", id, level)
		}
	}
	session, err := q.GetSession(ctx, 9)
	if err != nil || session.RunnerID != "remote" || session.Cwd != "" {
		t.Fatalf("location after migration: %+v %v", session, err)
	}
	a, err := q.GetBot(ctx, "a")
	if err != nil || a.Instructions != "shared" {
		t.Fatalf("instructions after upgrade: %+v %v", a, err)
	}
	var result string
	if err = upgraded.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
		t.Fatalf("integrity: %s %v", result, err)
	}
	if err = upgraded.QueryRowContext(ctx, "PRAGMA foreign_key_check").Scan(); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("foreign keys: %v", err)
	}
}
