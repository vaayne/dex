package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserProviderMigrationKeepsRoutesAndReferences(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	migrator, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrator.UpTo(ctx, 20261227001328); err != nil {
		t.Fatal(err)
	}
	_, err = conn.ExecContext(ctx, `
  INSERT INTO providers (id,name,api,base_url,api_key,models,created_at) VALUES
  ('openrouter','Router','','','fake-router','',1),
  ('amazon-bedrock','Bedrock','','','fake-aws','eu.anthropic.claude-test',2),
  ('cloudflare-workers-ai','Workers','','','fake-cf','',3),
  ('azure','Azure','','','fake-azure','',4),
  ('openai','Private endpoint','openai-completions','https://private.example/v1','fake-private','private-model',5);
  INSERT INTO bots (id,name,model_provider,model_id,created_at)
  VALUES ('router','Router','openrouter','anthropic/claude-test',1);
  INSERT INTO sessions (id,bot_id,channel_key,model_provider,model_id,created_at)
  VALUES (41,'router','main','openai','private-model',2);
 `)
	if err != nil {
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
	queries := sqlc.New(upgraded)
	for _, want := range []struct{ id, api, base, directory, models, key string }{
		{"openrouter", "anthropic-messages", "https://openrouter.ai/api", "openrouter", "", "fake-router"},
		{"amazon-bedrock", "bedrock-converse-stream", "", "amazon-bedrock", "eu.anthropic.claude-test", "fake-aws"},
		{"cloudflare-workers-ai", "openai-completions", "https://api.cloudflare.com/client/v4/accounts/{CLOUDFLARE_ACCOUNT_ID}/ai/v1", "cloudflare-workers-ai", "", "fake-cf"},
		{"azure", "openai-completions", "", "azure", "", "fake-azure"},
		{"openai", "openai-completions", "https://private.example/v1", "", "private-model", "fake-private"},
	} {
		got, err := queries.GetProvider(ctx, want.id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Api != want.api || got.BaseUrl != want.base || got.LegacyRoute != want.directory ||
			got.DirectoryID != want.directory || got.Models != want.models || got.ApiKey != want.key {
			t.Errorf("wrong migrated configuration for %s", want.id)
		}
	}
	for _, query := range []string{
		"SELECT COUNT(*) FROM bots WHERE id='router' AND model_provider='openrouter' AND model_id='anthropic/claude-test'",
		"SELECT COUNT(*) FROM sessions WHERE id=41 AND model_provider='openai' AND model_id='private-model'",
	} {
		var count int
		if err := upgraded.QueryRowContext(ctx, query).Scan(&count); err != nil || count != 1 {
			t.Fatalf("migration changed a model binding: %d %v", count, err)
		}
	}
}

func TestUserGoogleMigrationPreservesConnectionFields(t *testing.T) {
	t.Parallel()
	// Given a connection with all fields introduced by the previous migration.
	ctx := t.Context()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	migrator, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrator.UpTo(ctx, 20261228160000); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO providers (id,name,api,created_at,directory_id,legacy_route,connection,session_token,api_key) VALUES ('old','Old','bedrock-converse-stream',1,'amazon-bedrock','amazon-bedrock','{"region":"us-west-2"}','fake-session','fake-key')`); err != nil {
		t.Fatal(err)
	}
	readRow := func(id string) [15]string {
		t.Helper()
		var out [15]string
		if err := conn.QueryRowContext(ctx, `
			SELECT id, name, api, base_url, api_key, models, CAST(created_at AS TEXT), command, runner_id, args,
			       model_configs, directory_id, legacy_route, connection, session_token
			FROM providers WHERE id = ?
		`, id).Scan(
			&out[0], &out[1], &out[2], &out[3], &out[4], &out[5], &out[6], &out[7], &out[8], &out[9],
			&out[10], &out[11], &out[12], &out[13], &out[14],
		); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := readRow("old")
	// When a Google account is added after the upgrade.
	if _, err := migrator.UpTo(ctx, 20261228163237); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO providers (id,name,api,created_at) VALUES ('new','New','google-generative-ai',2)`); err != nil {
		t.Fatal(err)
	}
	// Then the old account survives, and a downgrade cannot silently discard either account.
	if _, err := migrator.Down(ctx); err == nil {
		t.Fatal("downgrade discarded an unsupported connection")
	}
	if after := readRow("old"); before != after {
		t.Fatalf("old connection changed: got %v, want %v", after, before)
	}
	if got := readRow("new"); got[2] != "google-generative-ai" {
		t.Fatalf("Google connection lost: %v", got)
	}
}
