package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUserPurgesRetiredTelegramSessionsWithoutLosingLiveHistory(t *testing.T) {
	t.Parallel()
	// Given a database at the schema before the purge, with one retired channel Session that
	// owns history and one live Session that references that history.
	ctx := t.Context()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "control.sqlite")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 20261214090000); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO bots(id, name, model_provider, model_id, created_at) VALUES ('default', 'Dex', '', '', 1);
INSERT INTO sessions(id, bot_id, channel_key, created_at) VALUES
    (1, 'default', 'chat:live', 1),
    (2, 'default', 'retired-telegram:-100', 1),
    (3, 'default', 'chat:live-child', 1);
UPDATE sessions SET parent_id = 2 WHERE id = 3;
INSERT INTO submissions(id, session_id, content, status, created_at, origin) VALUES
    ('live', 1, 'live input', 'done', 1, 'telegram:1'),
    ('retired', 2, 'retired input', 'done', 1, ''),
    ('live-child', 3, 'live child input', 'done', 1, '');
UPDATE submissions SET parent_request_id = 'retired', result_child_id = 3 WHERE id = 'live-child';
INSERT INTO monitors(id, operation_key, bot_id, session_id, root_request_id, source_submission_id, chain_depth, due_at, prompt, created_at, updated_at) VALUES
    ('retired-monitor', 'op:retired-monitor', 'default', 2, 'retired', 'retired', 0, 1, 'retired prompt', 1, 1),
    ('live-monitor', 'op:live-monitor', 'default', 1, 'live', 'retired', 0, 1, 'live prompt', 1, 1);
INSERT INTO outbox_messages(id, event_id, bot_id, session_id, source_submission_id, kind, peer, created_at) VALUES
    ('retired-message', 'event:retired', 'default', 2, 'retired', 'reply', 'telegram:-100', 1),
    ('live-message', 'event:live', 'default', 1, 'retired', 'reply', 'telegram:1', 1);
INSERT INTO operations(key, bot_id, session_id, source_request_id, action, result) VALUES
    ('op:retired', 'default', 2, 'retired', 'send', 'ok'),
    ('op:live', 'default', 1, 'retired', 'send', 'ok');
INSERT INTO questions(id, bot_id, session_id, source_submission_id, tool_operation_key, text, options_json, status, created_at) VALUES
    ('question', 'default', 2, 'retired', 'op:question', 'Approve?', '[]', 'open', 1);
INSERT INTO question_messages(bot_id, peer, remote_id, question_id) VALUES ('default', 'telegram:-100', '9', 'question');
INSERT INTO background_commands(id, call_key, session_id, source_request_id, wake, label, command, cwd, output_path, pid, pgid, process_started_at, state) VALUES
    ('retired-command', 'op:retired-command', 2, 'retired', 'exit', 'build', 'true', '/tmp', '/tmp/out', 1, 1, 1, 'exited'),
    ('live-command', 'op:live-command', 1, 'retired', 'exit', 'build', 'true', '/tmp', '/tmp/out', 1, 1, 1, 'exited');
INSERT INTO main_turn_stops(session_id, target) VALUES (2, 'task:1');
INSERT INTO acp_attempts(submission_id) VALUES ('retired');
INSERT INTO telegram_queue_acknowledgements(submission_id, outcome, updated_at) VALUES ('retired', 'accepted', 1);
INSERT INTO tasks(id, number, assignee_bot_id, title, created_at, updated_at, responsible_session_id) VALUES
    ('retired-task', 1, 'default', 'Retired Task', 1, 1, 2),
    ('live-task', 2, 'default', 'Live Task', 1, 1, 1);`); err != nil {
		t.Fatal(err)
	}

	// When the database upgrades through the purge.
	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatal(err)
	}

	// Then the retired channel history is gone, the live history survives, and no reference breaks.
	// A Monitor or command that lost its source cannot wake, so it goes with the retired input.
	for _, query := range []struct {
		name string
		sql  string
		want int
	}{
		{"retired sessions", `SELECT count(*) FROM sessions WHERE channel_key LIKE 'retired-telegram:%'`, 0},
		{"live sessions", `SELECT count(*) FROM sessions`, 2},
		{"orphaned monitors", `SELECT count(*) FROM monitors WHERE id = 'retired-monitor'`, 0},
		{"monitors without a source", `SELECT count(*) FROM monitors WHERE id = 'live-monitor'`, 0},
		{"orphaned messages", `SELECT count(*) FROM outbox_messages WHERE id = 'retired-message'`, 0},
		{"live messages", `SELECT count(*) FROM outbox_messages WHERE id = 'live-message' AND source_submission_id IS NULL`, 1},
		{"orphaned commands", `SELECT count(*) FROM background_commands WHERE id = 'retired-command'`, 0},
		{"commands without a source", `SELECT count(*) FROM background_commands WHERE id = 'live-command'`, 0},
		{"orphaned questions", `SELECT count(*) FROM questions`, 0},
		{"orphaned operations", `SELECT count(*) FROM operations WHERE key = 'op:retired'`, 0},
		{"live operations", `SELECT count(*) FROM operations WHERE key = 'op:live'`, 1},
		{"retired submissions", `SELECT count(*) FROM submissions WHERE id = 'retired'`, 0},
		{"live submissions", `SELECT count(*) FROM submissions WHERE id IN ('live', 'live-child')`, 2},
		{"orphaned session parent", `SELECT count(*) FROM sessions WHERE parent_id IS NOT NULL`, 0},
		{"orphaned request parent", `SELECT count(*) FROM submissions WHERE parent_request_id IS NOT NULL`, 0},
		{"retired task owner", `SELECT count(*) FROM tasks WHERE id = 'retired-task' AND responsible_session_id IS NULL`, 1},
		{"live task owner", `SELECT count(*) FROM tasks WHERE id = 'live-task' AND responsible_session_id = 1`, 1},
	} {
		t.Run(query.name, func(t *testing.T) {
			var got int
			if err := conn.QueryRowContext(ctx, query.sql).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != query.want {
				t.Fatalf("%s: want %d, got %d", query.sql, query.want, got)
			}
		})
	}
	var violations int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM pragma_foreign_key_check`).Scan(&violations); err != nil {
		t.Fatal(err)
	}
	if violations != 0 {
		t.Fatalf("purge broke %d foreign keys", violations)
	}
}
