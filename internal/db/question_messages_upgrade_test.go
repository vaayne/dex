package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUserKeepsQuotedQuestionsAfterAgentScopeUpgrade(t *testing.T) {
	t.Parallel()
	// Given a database with a question mapping from before agent-scoped remote IDs.
	path := filepath.Join(t.TempDir(), "control.sqlite")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	migrations, err := goose.NewProvider(goose.DialectSQLite3, old, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.UpTo(t.Context(), 20261110130000); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO agents (id, name, model_provider, model_id, created_at) VALUES ('first', 'First', 'faux', 'echo', 1), ('second', 'Second', 'faux', 'echo', 1)`,
		`INSERT INTO conversations (id, agent_id, channel_key, created_at) VALUES (1, 'first', 'main', 1), (2, 'second', 'main', 1)`,
		`INSERT INTO questions (id, agent_id, conversation_id, source_submission_id, tool_operation_key, text, options_json, status, created_at) VALUES ('q1', 'first', 1, 's1', 'first/1', 'First question?', '["Yes","No"]', 'open', 1), ('q2', 'second', 2, 's2', 'second/1', 'Second question?', '["Yes","No"]', 'open', 1)`,
		`INSERT INTO question_messages (peer, remote_id, question_id) VALUES ('telegram:7', '7001', 'q1')`,
	} {
		if _, err := old.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	// When the agent-scoping migration runs, another bot can use the same remote ID.
	if _, err := migrations.UpTo(t.Context(), 20261110142827); err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(t.Context(), `INSERT INTO question_messages (agent_id, peer, remote_id, question_id) VALUES ('second','telegram:7','7001','q2')`); err != nil {
		t.Fatal(err)
	}

	// Then both the old and the new quote resolve to the question of the correct bot.
	for agentID, want := range map[string]string{"first": "q1", "second": "q2"} {
		var got string
		err := old.QueryRowContext(t.Context(), `SELECT question_id FROM question_messages WHERE agent_id=? AND peer='telegram:7' AND remote_id='7001'`, agentID).Scan(&got)
		if err != nil || got != want {
			t.Fatalf("agent %s: got %q, want %q: %v", agentID, got, want, err)
		}
	}
}
