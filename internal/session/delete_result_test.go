package session

import (
	"errors"
	"testing"

	"github.com/recally-io/dex/internal/dbtest"
)

func TestUserDeletedBotRejectsClear(t *testing.T) {
	t.Parallel()
	r, sessionID, _ := deleteFixture(t)
	if _, err := r.conn.ExecContext(t.Context(), "UPDATE submissions SET status='done'"); err != nil {
		t.Fatal(err)
	}
	if err := dbtest.DeleteBot(t.Context(), r.conn, "bot"); err != nil {
		t.Fatal(err)
	}
	if err := r.service.Clear(t.Context(), "bot", sessionID, "clear-1", "web", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Clear err = %v, want ErrNotFound", err)
	}
}
