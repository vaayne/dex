package db_test

import (
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserSessionIDsDoNotPointAtNewSessionsAfterDeletion(t *testing.T) {
	t.Parallel()
	// Given a workspace with a historical link to the highest Session ID.
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	execBotSQL(t, conn, `INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('default', 'Dex', '', '', 1)`)
	execBotSQL(t, conn, `INSERT INTO sessions (id, bot_id, channel_key, created_at) VALUES (99, 'default', 'chat:old', 1)`)

	// When the old row is removed and the Owner creates and reopens a new Session.
	execBotSQL(t, conn, `DELETE FROM sessions WHERE id = 99`)
	q := sqlc.New(conn)
	params := sqlc.EnsureEmptySessionParams{UserID: "owner", BotID: "default", ChannelKey: "chat:new", CreatedAt: 2}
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
