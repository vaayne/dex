package runner_test

import (
	"errors"
	"path/filepath"
	"testing"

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
