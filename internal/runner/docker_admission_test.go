package runner

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserDockerDestroyChecksPendingTurns(t *testing.T) {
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

	const host = "host"
	const id = "docker-11111111111111111111111111111111"
	const bot = "bot"
	for _, runnerID := range []string{host, id} {
		if _, err := q.CreateRunner(ctx, sqlc.CreateRunnerParams{ID: runnerID, Name: runnerID, Kind: "runner", Config: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.ConfigureDockerHost(ctx, sqlc.ConfigureDockerHostParams{RunnerID: host}); err != nil {
		t.Fatal(err)
	}
	if err := q.CreateDockerRunner(ctx, sqlc.CreateDockerRunnerParams{RunnerID: id, HostID: host, Marker: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateBot(ctx, sqlc.CreateBotParams{ID: bot, Name: bot, RunnerID: id}); err != nil {
		t.Fatal(err)
	}
	session, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{UserID: "owner", BotID: bot, ChannelKey: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	input := sqlc.CreateSubmissionParams{ID: "queued", SessionID: session.ID, Source: db.SourceUser, Attachments: "[]"}
	assertDenied := func() {
		t.Helper()
		if _, err := m.Open(OwnerWorkdir(ctx, bot, id), bot, id); !errors.Is(err, ErrRunnerDenied) {
			t.Fatalf("Open = %v; want Runner access denied", err)
		}
		if _, err := q.CreateSubmission(ctx, input); !db.DockerRunnerAdmissionDenied(err) {
			t.Fatalf("CreateSubmission = %v; want Docker Runner admission denial", err)
		}
	}
	assertDenied() // creating

	if err := q.SetDockerRunnerPhase(ctx, sqlc.SetDockerRunnerPhaseParams{RunnerID: id, Phase: "ready"}); err != nil {
		t.Fatal(err)
	}
	code, err := m.Runners().IssuePersonalCode(ctx, "owner", id)
	if err != nil {
		t.Fatal(err)
	}
	token, err := m.Runners().Enroll(ctx, id, code)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := q.CreateSubmission(ctx, input); err != nil {
		t.Fatal(err)
	}
	if err := m.Docker().destroy(ctx, "owner", id, false); !errors.Is(err, ErrDockerConflict) {
		t.Fatalf("idle cleanup = %v; want conflict", err)
	}
	if row, err := q.GetDockerRunner(ctx, id); err != nil || row.Phase != "ready" {
		t.Fatalf("Runner after conflict: %+v, %v", row, err)
	}
	if err := m.Runners().Verify(ctx, id, token); err != nil {
		t.Fatalf("credentials changed after conflict: %v", err)
	}

	// The public destroy path accepts a busy instance. The offline management
	// host keeps the deleting record visible after admission and enrollment close.
	if err := m.Docker().Destroy(ctx, "owner", id); !errors.Is(err, ErrDockerUnavailable) {
		t.Fatalf("Destroy = %v; want offline Docker host", err)
	}
	if err := m.Runners().Verify(ctx, id, token); err == nil {
		t.Fatal("old token still works after destroy")
	}
	input.ID = "after-destroy"
	assertDenied() // deleting
}
