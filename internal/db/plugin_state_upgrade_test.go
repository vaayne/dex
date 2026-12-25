package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUserKeepsPluginStateWhenModuleSwitchesMerge(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 20261223190000); err != nil {
		t.Fatal(err)
	}
	// Given both single-module plugins and plugins with two module switches.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot', 'Bot', '', '', 1);
		INSERT INTO plugins (name, package, digest, manifest, sources_enabled, tools_enabled, tools_config) VALUES
			('both', x'00', 'digest', '{"sources":{},"tools":{}}', 1, 1, '{}'),
			('split', x'00', 'digest', '{"sources":{},"tools":{}}', 1, 0, '{"keep":true}'),
			('reverse', x'00', 'digest', '{"sources":{},"tools":{}}', 0, 1, '{}'),
			('source', x'00', 'digest', '{"sources":{}}', 1, 0, '{}'),
			('tool', x'00', 'digest', '{"tools":{}}', 0, 1, '{}');
		INSERT INTO sources (id, plugin_name, name, enabled, config, bot_id, poll_cursor)
			VALUES ('sub', 'split', 'Sub', 1, '{}', 'bot', '{"page":2}');
		INSERT INTO bot_plugin_tools (bot_id, plugin_name, tool_name, grant_token) VALUES ('bot', 'split', 'read', 'old');
		INSERT INTO plugin_kv (plugin_name, key, value, updated_at) VALUES ('split', 'keep', '42', 1);
		INSERT INTO sessions (id, bot_id, channel_key, created_at) VALUES (1, 'bot', 'main', 1);
		INSERT INTO submissions (id, session_id, content, status, source, created_at) VALUES
			('root', 1, '{}', 'done', 'user', 1),
			('plugin-answer', 1, '{}', 'pending', 'user', 1),
			('delete-answer', 1, '{}', 'pending', 'user', 1);
		INSERT INTO questions (id, bot_id, session_id, source_submission_id, tool_operation_key, text, options_json, status, action, answer_submission_id, approval, created_at) VALUES
			('plugin', 'bot', 1, 'root', 'plugin-op', 'Run once?', '[]', 'answered', 'plugin_approval', 'plugin-answer', '"digest"', 1),
			('delete', 'bot', 1, 'root', 'delete-op', 'Delete?', '[]', 'answered', 'bot_delete', 'delete-answer', '{"fingerprint":"safe"}', 1);
	`); err != nil {
		t.Fatal(err)
	}
	// When Dex migrates, it keeps user state and fences work admitted by a disabled Source.
	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT name || ':' || enabled FROM plugins ORDER BY name`,
		"both:1", "reverse:0", "source:1", "split:0", "tool:1")
	assertTaskBoardRows(t, conn, `SELECT tools_config FROM plugins WHERE name = 'split'`, `{"keep":true}`)
	assertTaskBoardRows(t, conn, `SELECT poll_cursor || ':' || generation FROM sources`, `{"page":2}:2`)
	assertTaskBoardRows(t, conn, `SELECT tool_name FROM bot_plugin_tools`, "read")
	assertTaskBoardRows(t, conn, `SELECT value FROM plugin_kv`, "42")
	assertTaskBoardRows(t, conn, `SELECT id || ':' || status FROM submissions ORDER BY id`,
		"delete-answer:pending", "plugin-answer:unanswered", "root:done")
	assertTaskBoardRows(t, conn, `SELECT id || ':' || status || ':' || coalesce(approval, '') FROM questions ORDER BY id`,
		`delete:answered:{"fingerprint":"safe"}`, "plugin:dismissed:")
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT bot_id || ':' || plugin_name || ':' || tool_name FROM effective_plugin_tools`, "bot:split:read")
	assertIntactSchema(t, conn)
}
