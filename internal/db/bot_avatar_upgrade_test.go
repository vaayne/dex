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

func TestUserKeepsBotAvatarAfterUpgrade(t *testing.T) {
	t.Parallel()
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
	if _, err = p.UpTo(ctx, 20261218110000); err != nil {
		t.Fatal(err)
	}
	if _, err = conn.ExecContext(ctx, `INSERT INTO bots(id,name,model_provider,model_id,avatar,created_at) VALUES ('a','A','p','m','mascot:fox',1)`); err != nil {
		t.Fatal(err)
	}
	if err = conn.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	q := sqlc.New(upgraded)
	a, err := q.GetBot(ctx, "a")
	if err != nil || a.Avatar != "mascot:fox" {
		t.Fatalf("upgraded bot: %+v %v", a, err)
	}
	// Bloub avatars are accepted by the updated CHECK constraint; bogus values are rejected.
	if _, err := upgraded.ExecContext(ctx, `UPDATE bots SET avatar = 'bloub:plush:nexo' WHERE id = 'a'`); err != nil {
		t.Fatalf("bloub avatar rejected: %v", err)
	}
	if _, err := upgraded.ExecContext(ctx, `UPDATE bots SET avatar = 'bogus:value' WHERE id = 'a'`); err == nil {
		t.Fatal("bogus avatar accepted")
	}
	if err := q.SetBotAvatarImage(ctx, sqlc.SetBotAvatarImageParams{BotID: "a", ContentType: "image/png", Data: []byte{0x89, 0x50}}); err != nil {
		t.Fatal(err)
	}
	row, err := q.GetBotAvatarImage(ctx, "a")
	if err != nil || row.ContentType != "image/png" || len(row.Data) != 2 {
		t.Fatalf("avatar image: %+v %v", row, err)
	}
	// The stored type is limited to the image types an upload can sniff to.
	if err := q.SetBotAvatarImage(ctx, sqlc.SetBotAvatarImageParams{BotID: "a", ContentType: "image/gif", Data: []byte("x")}); err == nil {
		t.Fatal("gif avatar stored")
	}
	var result string
	if err = upgraded.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
		t.Fatalf("integrity: %s %v", result, err)
	}
	if err = upgraded.QueryRowContext(ctx, "PRAGMA foreign_key_check").Scan(); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("foreign keys: %v", err)
	}
}
