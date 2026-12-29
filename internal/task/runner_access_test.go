package task

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserEphemeralRunnerRejectsWhitespaceHostID(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlc.New(conn)
	if _, err := q.CreateBot(ctx, sqlc.CreateBotParams{ID: "coder", Name: "Coder", RunnerID: "local"}); err != nil {
		t.Fatal(err)
	}
	svc := New(conn, nil)

	// Explicitly omitted HostID remains compatible.
	omitted, err := svc.CreateTask(ctx, Owner, db.SourceUser, CreateTaskParams{
		AssigneeBotID:   "coder",
		Title:           "Omitted HostID",
		Status:          StatusReady,
		EphemeralRunner: &EphemeralRunnerConfig{},
	})
	if err != nil || omitted.ID == "" {
		t.Fatalf("CreateTask(omitted HostID) = %+v, %v; want success", omitted, err)
	}

	// Explicit whitespace-only HostID must be rejected, never silently treated as omitted.
	if _, err := svc.CreateTask(ctx, Owner, db.SourceUser, CreateTaskParams{
		AssigneeBotID:   "coder",
		Title:           "Blank HostID",
		Status:          StatusReady,
		EphemeralRunner: &EphemeralRunnerConfig{HostID: "   "},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateTask(whitespace HostID) = %v; want ErrInvalid", err)
	}
}
