package account

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/host/workspacelock"
)

func TestUserConfirmsRecoveryBeforeOfflineEnrollment(t *testing.T) {
	t.Parallel()
	ctx, dir := t.Context(), t.TempDir()
	canceled := errors.New("owner canceled confirmation")
	_, err := Initialize(ctx, dir, func(string) error {
		lock, err := workspacelock.Acquire(dir)
		if err == nil {
			_ = workspacelock.Release(lock)
			t.Fatal("confirmation did not hold the data directory lock")
		}
		return canceled
	})
	if !errors.Is(err, canceled) {
		t.Fatalf("canceled confirmation: %v", err)
	}

	dbFile := filepath.Join(dir, "control.sqlite")
	conn, err := db.Open(ctx, dbFile)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := sqlc.New(conn).LegacyAccessAllowed(ctx)
	if err != nil || !legacy.Bool {
		t.Fatalf("canceled confirmation retired original access: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	var proof string
	token, err := Initialize(ctx, dir, func(code string) error {
		proof = code
		return nil
	})
	if err != nil || proof == "" {
		t.Fatalf("confirmed enrollment: %v", err)
	}
	conn, err = db.Open(ctx, dbFile)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	newToken, _, err := Recover(ctx, conn, proof)
	if err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)
	if _, err := Authenticate(ctx, q, token); !errors.Is(err, ErrDenied) {
		t.Fatalf("old token after recovery: %v", err)
	}
	if owner, err := Authenticate(ctx, q, newToken); err != nil || owner.ID != "owner" {
		t.Fatalf("owner access after recovery: %v", err)
	}
}
