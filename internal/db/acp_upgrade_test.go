package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestUserGetsAReplacementAcpSessionAfterUpgrade(t *testing.T) {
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

	// Given a confirmed CLI session before the input anchor migration.
	if _, err := provider.UpTo(ctx, 20261207031956); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot', 'Bot', '', '', 1);
INSERT INTO sessions (id, bot_id, channel_key, created_at) VALUES (1, 'bot', 'main', 1);
INSERT INTO acp_bindings (session_id, provider_id, host_key, external_id, creation_started, process_group, seen_task, needs_context)
VALUES (1, 'cli', 'host', 'confirmed', 1, 123, 456, 0);
`); err != nil {
		t.Fatal(err)
	}

	// The next turn needs a handoff. It must still check the old group before launch.
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT json_array(external_id, process_group, seen_input) FROM acp_bindings`, `["confirmed",123,0]`)
	assertTaskBoardRows(t, conn, `SELECT name FROM pragma_table_info('acp_bindings') WHERE name IN ('seen_task', 'needs_context')`)
}

func TestUserKeepsAcpSessionAndUsageAcrossColumnCleanup(t *testing.T) {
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

	const before = 20261207153450
	const after = 20261208040822
	if _, err := provider.UpTo(ctx, before); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot', 'Bot', '', '', 1);
INSERT INTO sessions (id, bot_id, channel_key, created_at, acp_mode) VALUES (1, 'bot', 'main', 1, 'plan');
INSERT INTO acp_bindings (session_id, provider_id, host_key, external_id, creation_started, seen_input, protocol_version, commands_json, usage_json)
VALUES (1, 'cli', 'host', 'confirmed', 1, 42, 2, '[]', '{"used":3,"size":10}');
`); err != nil {
		t.Fatal(err)
	}

	if _, err := provider.UpTo(ctx, after); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT name FROM pragma_table_info('sessions') WHERE name = 'acp_mode'`)
	assertTaskBoardRows(t, conn, `SELECT name FROM pragma_table_info('acp_bindings') WHERE name IN ('protocol_version', 'commands_json')`)
	assertTaskBoardRows(t, conn, `SELECT json_array(external_id, seen_input, json(usage_json)) FROM acp_bindings`, `["confirmed",42,{"used":3,"size":10}]`)
	if _, err := provider.DownTo(ctx, before); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT acp_mode FROM sessions`, "")
	assertTaskBoardRows(t, conn, `SELECT json_array(external_id, seen_input, json(usage_json), protocol_version, commands_json) FROM acp_bindings`, `["confirmed",42,{"used":3,"size":10},0,""]`)
	assertTaskBoardRows(t, conn, `SELECT * FROM pragma_foreign_key_check`)
}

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
		('gemini', 'Gemini', 'acp', '/opt/bin/gemini', 8),
		('custom', 'Custom', 'acp', '/bin/plain', 9)`); err != nil {
		t.Fatal(err)
	}

	// The upgrade saves the old arguments for each ACP command.
	if _, err := provider.UpTo(ctx, 20261207031956); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT args FROM providers ORDER BY created_at`, "acp", "acp", "", "", "", "acp --disable-telemetry --cli_log_file /dev/null", "", "--acp", "acp")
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
