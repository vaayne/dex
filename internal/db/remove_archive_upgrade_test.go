package db_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
)

func beforeArchiveRemoval(t *testing.T) (string, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(name string) bool {
		return !strings.HasSuffix(name, "_remove_archive.sql")
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	return path, conn
}

func TestUserMustPurgeArchivedBotsExplicitlyBeforeUpgrade(t *testing.T) {
	t.Parallel()
	// Given a workspace with an archived Bot.
	path, old := beforeArchiveRemoval(t)
	execBotSQL(t, old, `INSERT INTO bots (id, name, model_provider, model_id, created_at, archived_at)
		VALUES ('retired', 'Retired', '', '', 1, 2)`)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	// When Dex starts with the new version, it must not delete or reactivate the Bot.
	conn, err := db.Open(t.Context(), path)
	if conn != nil {
		_ = conn.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "dex purge-archived-bots") {
		t.Fatalf("startup must require explicit offline purge, got %v", err)
	}

	// Then the old Bot remains archived and its settings remain recoverable.
	old, err = sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = old.Close() }()
	var archivedAt int64
	if err := old.QueryRowContext(t.Context(), `SELECT archived_at FROM bots WHERE id = 'retired'`).Scan(&archivedAt); err != nil || archivedAt != 2 {
		t.Fatalf("archived Bot changed: %d, %v", archivedAt, err)
	}
}

func TestUserKeepsPreviouslyArchivedSessionHistoryWithoutRevivingWork(t *testing.T) {
	t.Parallel()
	// Given a previously archived Session, a completed message and a waiting question on it.
	path, old := beforeArchiveRemoval(t)
	for _, stmt := range []string{
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('default', 'Dex', '', '', 1)`,
		`INSERT INTO sessions (id, bot_id, channel_key, created_at, archived_at, seen_at) VALUES (4, 'default', 'chat:old', 1, 6, 3)`,
		`INSERT INTO submissions (id, session_id, content, status, created_at, settled_at) VALUES ('old-input', 4, 'historic text', 'done', 2, 9)`,
		`INSERT INTO questions (id, bot_id, session_id, source_submission_id, tool_operation_key, text, options_json, status, created_at)
		 VALUES ('old-question', 'default', 4, 'old-input', 'make-question', 'Waiting?', '[]', 'open', 3)`,
	} {
		execBotSQL(t, old, stmt)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	// When the Owner upgrades, the history remains available but read and no longer waits.
	conn, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	var seen int64
	var content, status string
	err = conn.QueryRowContext(t.Context(), `SELECT c.seen_at, s.content, q.status FROM sessions c
		JOIN submissions s ON s.session_id = c.id JOIN questions q ON q.session_id = c.id WHERE c.id = 4`).Scan(&seen, &content, &status)
	if err != nil || seen != 9 || content != "historic text" || status != "dismissed" {
		t.Fatalf("history = (%d, %q, %q), %v", seen, content, status, err)
	}
}

func TestUserSessionIDsDoNotPointAtNewSessionsAfterDeletion(t *testing.T) {
	t.Parallel()
	// Given a workspace with a historical link to the highest Session ID.
	path, old := beforeArchiveRemoval(t)
	execBotSQL(t, old, `INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('default', 'Dex', '', '', 1)`)
	execBotSQL(t, old, `INSERT INTO sessions (id, bot_id, channel_key, created_at) VALUES (99, 'default', 'chat:old', 1)`)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	// When the old row is removed and the Owner creates and reopens a new Session.
	execBotSQL(t, conn, `DELETE FROM sessions WHERE id = 99`)
	q := sqlc.New(conn)
	params := sqlc.EnsureEmptySessionParams{BotID: "default", ChannelKey: "chat:new", CreatedAt: 2}
	first, err := q.EnsureEmptySession(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	second, err := q.EnsureEmptySession(t.Context(), params)
	// Then the old link stays missing and reopening does not change the new link.
	if err != nil || first.ID <= 99 || first.ID != second.ID {
		t.Fatalf("new Session IDs: %d and %d, %v", first.ID, second.ID, err)
	}
}
