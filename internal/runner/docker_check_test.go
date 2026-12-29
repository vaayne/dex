package runner

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserDockerCheckHostOfflineAndUnknown(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	dir := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlc.New(conn)
	m := NewManager(ManagerConfig{DataDir: dir, Queries: q, DB: conn})
	defer m.Close(ctx)

	// Given an unknown runner ID, CheckHost returns sql.ErrNoRows.
	if _, err := m.Docker().CheckHost(ctx, "missing-host"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("CheckHost(missing) = %v; want sql.ErrNoRows", err)
	}

	// Given a saved Docker host that has not paired yet, CheckHost reports saved/offline cleanly.
	const hostID = "docker-host-1"
	const imageID = "sha256:a8f3c6b7a8f3c6b7a8f3c6b7a8f3c6b7a8f3c6b7a8f3c6b7a8f3c6b7a8f3c6b7"
	if _, err := q.CreateRunner(ctx, sqlc.CreateRunnerParams{
		ID: hostID, Name: "Docker Host 1", Kind: "runner", Config: "{}",
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.Docker().Configure(ctx, hostID, imageID, "https://dex.example.org"); err != nil {
		t.Fatal(err)
	}

	check, err := m.Docker().CheckHost(ctx, hostID)
	if err != nil {
		t.Fatalf("CheckHost(offline) err = %v", err)
	}
	if check.Ready || check.Online || check.LinuxAgent || check.RootlessDocker || check.ImagePresent {
		t.Fatalf("CheckHost(offline) = %+v; want all flags false", check)
	}
	if check.Message == "" {
		t.Fatal("CheckHost(offline) returned empty message")
	}
}
