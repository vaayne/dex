package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUserBotDeletionCannotReopenNativeState(t *testing.T) {
	t.Parallel()
	// Given a Bot with native history and an idle Harness.
	dir := t.TempDir()
	bots := coreEngine(t, Config{DataDir: dir})
	ref := coreCreate(t, bots, "retired", coreOptions("echo"))

	// When its deletion reserves the runtime, then the persisted app data is removed.
	lease, err := bots.ReserveDelete(t.Context(), ref.BotID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Abort()
	if err := lease.CommitClose(t.Context()); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "agents", ref.BotID)
	if err := os.RemoveAll(home); err != nil {
		t.Fatal(err)
	}

	// Then even a stale caller cannot recreate the Bot directory.
	if _, err := bots.Create(t.Context(), ref.BotID, coreOptions("echo")); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("stale native create returned %v", err)
	}
	if _, err := os.Lstat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted Bot home: %v", err)
	}
}

func TestUserShutdownWaitsForReservedBotDeletion(t *testing.T) {
	t.Parallel()
	// Given an idle Bot with a deletion reservation not yet resolved by control.
	bots := coreEngine(t, Config{})
	ref := coreCreate(t, bots, "retired", coreOptions("echo"))
	lease, err := bots.ReserveDelete(t.Context(), ref.BotID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Abort()

	// When global shutdown starts, the reservation is canceled, but shutdown cannot release
	// resources still owned by the deletion lease.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- bots.Close(ctx) }()
	select {
	case <-lease.Context().Done():
	case <-ctx.Done():
		t.Fatal("shutdown did not cancel the reservation")
	}
	select {
	case err := <-done:
		t.Fatalf("shutdown completed before the reservation resolved: %v", err)
	default:
	}
	lease.Abort()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
