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

	// Unpaired saved host reports Paired=false.
	hosts, _, err := m.Docker().Hosts(ctx)
	if err != nil {
		t.Fatalf("Hosts(unpaired) err = %v", err)
	}
	if len(hosts) != 1 || hosts[0].RunnerID != hostID || hosts[0].Paired || hosts[0].Online {
		t.Fatalf("Hosts(unpaired) = %+v; want 1 unpaired offline host", hosts)
	}

	// Once enrolled, the host reports Paired=true even while offline, and issuing another code conflicts.
	code, err := m.Runners().IssueCode(ctx, hostID)
	if err != nil {
		t.Fatalf("IssueCode(first) err = %v", err)
	}
	if _, err := m.Runners().Enroll(ctx, hostID, code); err != nil {
		t.Fatalf("Enroll err = %v", err)
	}
	hosts, _, err = m.Docker().Hosts(ctx)
	if err != nil {
		t.Fatalf("Hosts(paired) err = %v", err)
	}
	if len(hosts) != 1 || !hosts[0].Paired || hosts[0].Online {
		t.Fatalf("Hosts(paired) = %+v; want 1 paired offline host", hosts)
	}
	if _, err := m.Runners().IssueCode(ctx, hostID); !errors.Is(err, ErrRunnerConflict) {
		t.Fatalf("IssueCode(already paired) = %v; want ErrRunnerConflict", err)
	}
}
