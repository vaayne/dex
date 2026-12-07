package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestUserKeepsACPArgumentsAcrossUpgrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}

	// Given providers saved before Dex let the owner set CLI arguments.
	if _, err := provider.UpTo(ctx, 20261129144040); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO providers (id, name, api, command, created_at) VALUES
		('team', 'Team', 'acp', 'team-acp', 1),
		('other', 'Other', 'acp', '/bin/other-acp', 2),
		('claude', 'Claude', 'acp', 'claude-agent-acp', 3),
		('alias', 'Claude alias', 'acp', '/bin/claude-code-acp', 4),
		('codex', 'Codex', 'acp', '/bin/codex-acp', 5),
		('agy', 'Antigravity', 'acp', 'agy', 6),
		('gateway', 'Gateway', 'openai-responses', 'other-acp', 7),
		('copilot', 'Copilot', 'acp', 'copilot', 8),
		('qwen', 'Qwen', 'acp', 'qwen', 9),
		('auggie', 'Auggie', 'acp', 'auggie', 10),
		('cline', 'Cline', 'acp', 'cline', 11),
		('droid', 'Droid', 'acp', '/opt/bin/droid', 12),
		('kimi', 'Kimi', 'acp', 'kimi', 13)`); err != nil {
		t.Fatal(err)
	}

	// When the database upgrades, only commands with a changed preset get explicit arguments.
	if _, err := provider.UpTo(ctx, 20261207031956); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT args FROM providers ORDER BY created_at`, "acp", "acp", "", "", "", "", "",
		"acp", "acp", "acp", "acp", "acp", "")
}

func TestUserKeepsHTTPProvidersAcrossACPUpgradeAndRollback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "control.sqlite")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}

	// Given providers saved before ACP support.
	if _, err := provider.UpTo(ctx, 20261129021402); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO providers (id, name, api, base_url, api_key, models, created_at) VALUES
		('anthropic', 'Anthropic', '', '', 'builtin-key', '', 1),
		('gateway', 'Gateway', 'openai-responses', 'https://example.test', 'custom-key', 'one,two', 2)`); err != nil {
		t.Fatal(err)
	}

	// When the database upgrades, existing providers gain an empty command.
	if _, err := provider.UpTo(ctx, 20261129144040); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT command FROM providers ORDER BY created_at`, "", "")
	if _, err := conn.ExecContext(ctx, `INSERT INTO providers (id, name, api, command, created_at) VALUES ('agy', 'Local', 'acp', 'agy', 3)`); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT name FROM pragma_table_list WHERE name IN ('acp_attempts', 'acp_bindings', 'providers') AND strict = 1 ORDER BY name`, "acp_attempts", "acp_bindings", "providers")

	// Then rollback keeps the previous providers and removes unsupported ACP settings.
	if _, err := provider.Down(ctx); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT json_array(id, name, api, base_url, api_key, models, created_at) FROM providers ORDER BY created_at`,
		`["anthropic","Anthropic","","","builtin-key","",1]`,
		`["gateway","Gateway","openai-responses","https://example.test","custom-key","one,two",2]`)
	assertTaskBoardRows(t, conn, `SELECT name FROM sqlite_schema WHERE name IN ('acp_attempts', 'acp_bindings')`)
	assertTaskBoardRows(t, conn, `SELECT name FROM pragma_table_info('providers') WHERE name = 'command'`)
	_, err = conn.ExecContext(ctx, `INSERT INTO providers (id, name, api, created_at) VALUES ('agy', 'Local', 'acp', 3)`)
	assertTaskBoardSQLiteError(t, err, sqlite3.SQLITE_CONSTRAINT_CHECK)
}
