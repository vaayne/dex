package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestUserKeepsLinkedSessionWhenBoardSupportsMultipleSessions(t *testing.T) {
	t.Parallel()
	// Given an existing Task that links a child of another Bot.
	path := filepath.Join(t.TempDir(), "control.sqlite")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, old, migrationFS(t, func(name string) bool {
		return name <= "20261125080000_simplified_single_owner_architecture.sql"
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	exec := func(conn *sql.DB, stmt string) {
		t.Helper()
		if _, err := conn.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	exec(old, `INSERT INTO agents (id, name, model_provider, model_id, created_at) VALUES ('owner', 'Owner', 'faux', 'echo', 1), ('coder', 'Coder', 'faux', 'echo', 1)`)
	exec(old, `INSERT INTO conversations (id, agent_id, channel_key, created_at) VALUES (1, 'coder', 'chat:coder', 10), (2, 'owner', 'chat:owner', 20)`)
	exec(old, `INSERT INTO work_tasks (id, agent_id, title, created_at, updated_at) VALUES ('task', 'owner', 'Ship login', 2, 30)`)
	exec(old, `INSERT INTO work_task_sessions (task_id, conversation_id) VALUES ('task', 1)`)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	// When dex upgrades the database, the old link remains without changing the Owner Bot.
	conn, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	assertTaskBoardRows(t, conn, `SELECT json_array(t.assignee_bot_id, c.bot_id, e.linked_at)
		FROM tasks t JOIN task_sessions e ON e.task_id = t.id JOIN sessions c ON c.id = e.session_id WHERE e.session_id = 1`,
		`["owner","coder",10]`)

	// Then a second Session can be linked, and the database keeps one link per Session.
	exec(conn, `INSERT INTO task_sessions (task_id, session_id, linked_at, user_id) VALUES ('task', 2, 40, 'owner')`)
	_, err = conn.ExecContext(t.Context(), `INSERT INTO task_sessions (task_id, session_id, linked_at, user_id) VALUES ('task', 2, 50, 'owner')`)
	assertTaskBoardSQLiteError(t, err, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY)
}
