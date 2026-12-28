package runner_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
)

func TestUserCannotSelectDockerManagementHostOrAnotherBotsInstance(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)
	m := runner.NewManager(runner.ManagerConfig{DataDir: dir, Queries: q, DB: conn})
	t.Cleanup(func() { _ = m.Close(ctx) })

	// Given a management-host registration and two independent Docker bindings.
	const hostID = "management"
	const managedID = "docker-11111111111111111111111111111111"
	const otherID = "docker-22222222222222222222222222222222"
	for id, name := range map[string]string{hostID: "Docker Host", managedID: "Project A", otherID: "Project C"} {
		if _, err := q.CreateRunner(ctx, sqlc.CreateRunnerParams{ID: id, Name: name, Kind: "runner", Config: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.ConfigureDockerHost(ctx, sqlc.ConfigureDockerHostParams{RunnerID: hostID}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{managedID, otherID} {
		if err := q.CreateDockerRunner(ctx, sqlc.CreateDockerRunnerParams{RunnerID: id, HostID: hostID, Marker: id}); err != nil {
			t.Fatal(err)
		}
		if err := q.SetDockerRunnerPhase(ctx, sqlc.SetDockerRunnerPhaseParams{RunnerID: id, Phase: "ready"}); err != nil {
			t.Fatal(err)
		}
	}
	for id, runnerID := range map[string]string{"a": managedID, "b": managedID, "c": otherID, "legacy": hostID, "local-bot": ""} {
		if _, err := q.CreateBot(ctx, sqlc.CreateBotParams{ID: id, Name: id, RunnerID: runnerID}); err != nil {
			t.Fatal(err)
		}
	}

	// When Sessions choose a Runner, compare its final canonical ID against the saved grant.
	for _, tc := range []struct{ bot, ref string }{
		{"legacy", ""}, {"local-bot", hostID}, {"local-bot", "docker host"},
		{"c", managedID}, {"c", "project a"}, {"c", runner.LocalID},
		{"local-bot", managedID},
	} {
		if _, err := m.Stamp(ctx, tc.bot, tc.ref); !errors.Is(err, runner.ErrRunnerDenied) {
			t.Errorf("Stamp(%q, %q) = %v; want Runner access denied", tc.bot, tc.ref, err)
		}
	}
	// Then A and B can select the same instance and the legacy Local Runner still resolves.
	for _, tc := range []struct{ bot, ref string }{{"a", ""}, {"b", "project a"}, {"local-bot", runner.LocalID}} {
		if _, err := m.Stamp(ctx, tc.bot, tc.ref); err != nil {
			t.Errorf("Stamp(%q, %q): %v", tc.bot, tc.ref, err)
		}
	}
}

func TestUserDockerDestroySerializesWithTurnAdmission(t *testing.T) {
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
	m := runner.NewManager(runner.ManagerConfig{DataDir: dir, Queries: q, DB: conn})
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
	session, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: bot, ChannelKey: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	input := sqlc.CreateSubmissionParams{ID: "queued", SessionID: session.ID, Source: db.SourceUser, Attachments: "[]"}
	assertDenied := func() {
		t.Helper()
		if _, err := m.Open(runner.OwnerWorkdir(ctx, bot, id), bot, id); !errors.Is(err, runner.ErrRunnerDenied) {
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
	code, err := m.Runners().IssueCode(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	token, err := m.Runners().Enroll(ctx, id, code)
	if err != nil {
		t.Fatal(err)
	}

	// Admission has the writer first. Destroy must check for the Turn after it commits.
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := q.WithTx(tx).CreateSubmission(ctx, input); err != nil {
		t.Fatal(err)
	}
	destroyed := make(chan error, 1)
	go func() { destroyed <- m.Docker().Destroy(ctx, id, false) }()
	select {
	case err := <-destroyed:
		t.Fatalf("Destroy completed while admission owned the writer: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-destroyed:
		if !errors.Is(err, runner.ErrDockerConflict) {
			t.Fatalf("Destroy = %v; want conflict", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if row, err := q.GetDockerRunner(ctx, id); err != nil || row.Phase != "ready" {
		t.Fatalf("Runner after conflict: %+v, %v", row, err)
	}
	if err := m.Runners().Verify(ctx, id, token); err != nil {
		t.Fatalf("credentials changed after conflict: %v", err)
	}

	// With the queue drained, Destroy commits before the next submission. The
	// offline management host leaves the deleting state visible.
	if _, err := conn.ExecContext(ctx, "DELETE FROM submissions WHERE id = ?", input.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.Docker().Destroy(ctx, id, false); !errors.Is(err, runner.ErrDockerUnavailable) {
		t.Fatalf("Destroy = %v; want offline Docker host", err)
	}
	assertDenied() // deleting
}
