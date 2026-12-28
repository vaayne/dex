package engine

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
)

func TestUserCannotPinARestrictedCLIRunner(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	// Given a previously saved CLI host that is now reserved for Docker management.
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)
	const host = "manager"
	const managed = "docker-11111111111111111111111111111111"
	for _, id := range []string{host, managed} {
		if _, err := q.CreateRunner(ctx, sqlc.CreateRunnerParams{ID: id, Name: id, Kind: "runner", Config: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.ConfigureDockerHost(ctx, sqlc.ConfigureDockerHostParams{RunnerID: host}); err != nil {
		t.Fatal(err)
	}
	if err := q.CreateDockerRunner(ctx, sqlc.CreateDockerRunnerParams{RunnerID: managed, HostID: host, Marker: managed}); err != nil {
		t.Fatal(err)
	}
	for bot, id := range map[string]string{"legacy": "", "isolated": managed} {
		if _, err := q.CreateBot(ctx, sqlc.CreateBotParams{ID: bot, Name: bot, RunnerID: id}); err != nil {
			t.Fatal(err)
		}
	}
	data := t.TempDir()
	manager := runner.NewManager(runner.ManagerConfig{DataDir: data, Queries: q, DB: conn})
	a := coreEngine(t, Config{DataDir: data, ExecEnv: manager, CLIRunners: manager.Runners()})
	for _, bot := range []string{"legacy", "isolated"} {
		if _, err := a.harness(ctx, bot); err != nil {
			t.Fatal(err)
		}
	}

	// An explicit path still requires access to the project and final execution Runner.
	cwd := t.TempDir()
	for _, tc := range []struct{ bot, project, cli string }{
		{"legacy", host, runner.LocalID},
		{"legacy", managed, runner.LocalID},
		{"legacy", runner.LocalID, host},
		{"isolated", managed, runner.LocalID},
	} {
		if _, err := a.PinCLITurn(ctx, tc.cli, tc.bot, 1, CLITarget{RunnerID: tc.project, Cwd: cwd}); !errors.Is(err, runner.ErrRunnerDenied) {
			t.Errorf("pin %s project %s via %s = %v, want Runner access denied", tc.bot, tc.project, tc.cli, err)
		}
	}
	if _, err := a.Catalog.remoteCLILauncher(ctx, host); !errors.Is(err, runner.ErrRunnerDenied) {
		t.Errorf("probe of saved management host = %v, want Runner access denied", err)
	}
}
