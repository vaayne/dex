package db_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/account"
)

func TestUserUpgradesRollsBackAndEnrollsAnExistingWorkspace(t *testing.T) {
	t.Parallel()

	ctx, dir := t.Context(), t.TempDir()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "control.sqlite")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	const legacy = 20261227001328
	if _, err := p.UpTo(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('default', 'Legacy Bot', '', '', 1);
		INSERT INTO prompts (id, name, body) VALUES ('existing', 'Legacy Prompt', 'Keep this text');
		INSERT INTO access_token (id, token) VALUES (1, 'fixture');
		INSERT INTO telegram_settings (bot_id, token, allowed_users) VALUES ('default', '42:fixture', '91');
	`); err != nil {
		t.Fatal(err)
	}
	check := func(wantVersion int64) {
		t.Helper()
		if version, err := p.GetDBVersion(ctx); err != nil || version != wantVersion {
			t.Fatalf("schema version: got %d, want %d, error %v", version, wantVersion, err)
		}
		assertTaskBoardRows(t, conn, "SELECT name FROM bots WHERE id = 'default'", "Legacy Bot")
		assertTaskBoardRows(t, conn, "SELECT body FROM prompts WHERE id = 'existing'", "Keep this text")
		assertTaskBoardRows(t, conn, "SELECT allowed_users FROM telegram_settings WHERE bot_id = 'default'", "91")
		assertTaskBoardRows(t, conn, "SELECT * FROM pragma_foreign_key_check")
	}
	check(legacy)
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	latest, err := p.GetDBVersion(ctx)
	if err != nil || latest <= legacy {
		t.Fatalf("upgraded schema: %d, %v", latest, err)
	}
	check(latest)
	assertTaskBoardRows(t, conn, "SELECT id FROM account_enrollment")
	if _, err := p.DownTo(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	check(legacy)
	assertTaskBoardRows(t, conn, "SELECT token FROM access_token", "fixture")
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	check(latest)
	if _, err := account.Initialize(ctx, dir, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, "SELECT CAST(id AS TEXT) FROM account_enrollment", "1")
	if _, err := p.DownTo(ctx, legacy); err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
		t.Fatalf("enrolled downgrade should fail: %v", err)
	}
	check(latest)
	assertTaskBoardRows(t, conn, "SELECT CAST(id AS TEXT) FROM account_enrollment", "1")
}
