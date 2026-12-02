package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestOwnerKeepsQuestionsWhenToolApprovalsAreAddedAndRemoved(t *testing.T) {
	t.Parallel()
	// Given a database with an open archive Question from before tool approvals.
	path := filepath.Join(t.TempDir(), "control.sqlite")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, raw, migrationFS(t, func(name string) bool { return name <= "20261129170000_tool_approvals.sql" }))
	if err != nil {
		t.Fatal(err)
	}
	const before = 20261129160000
	if _, err := provider.UpTo(t.Context(), before); err != nil {
		t.Fatal(err)
	}
	const insert = `INSERT INTO questions (id, bot_id, session_id, source_submission_id, tool_operation_key, text, options_json, status, action, created_at)
		VALUES (?, 'bot', ?, ?, ?, 'Allow?', '["Yes","No"]', ?, ?, 1)`
	if _, err := raw.ExecContext(t.Context(), insert, "archive", 1, "s1", "bot/1", "open", "archive"); err != nil {
		t.Fatal(err)
	}

	// When the migration runs, the old Question has no approval, and an approval must be JSON.
	if _, err := provider.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	var approval sql.NullString
	if err := raw.QueryRowContext(t.Context(), "SELECT approval FROM questions WHERE id = 'archive'").Scan(&approval); err != nil || approval.Valid {
		t.Fatalf("an old Question got an approval: %v %v", approval, err)
	}
	if _, err := raw.ExecContext(t.Context(), insert, "tool", 2, "s2", "bot/2", "answered", "tool"); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(t.Context(), "UPDATE questions SET approval = 'not json' WHERE id = 'tool'"); err == nil {
		t.Fatal("an approval that is not JSON was saved")
	}
	if _, err := raw.ExecContext(t.Context(), `UPDATE questions SET approval = '{"tool":"bash","usedBy":""}' WHERE id = 'tool'`); err != nil {
		t.Fatal(err)
	}

	// Then a rollback closes the waiting tool Question, which an older build cannot decide, and keeps
	// the other Question.
	if _, err := provider.DownTo(t.Context(), before); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	for id, want := range map[string]string{"archive": "open", "tool": "dismissed"} {
		var status string
		if err := raw.QueryRowContext(t.Context(), "SELECT status FROM questions WHERE id = ?", id).Scan(&status); err != nil || status != want {
			t.Fatalf("question %s after the rollback: %s %v; want %s", id, status, err, want)
		}
	}
}
