package runner_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
)

func TestUserTaskDockerRunnerRequiresCurrentSessionGrant(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlc.New(conn)
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	const id = "docker-11111111111111111111111111111111"
	for _, row := range []struct{ id, name string }{{"host", "Docker Host"}, {id, "Task Workspace"}} {
		if _, err := q.CreateRunner(ctx, sqlc.CreateRunnerParams{ID: row.id, Name: row.name, Kind: "runner", Config: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.ConfigureDockerHost(ctx, sqlc.ConfigureDockerHostParams{RunnerID: "host"}); err != nil {
		t.Fatal(err)
	}
	if err := q.CreateDockerRunner(ctx, sqlc.CreateDockerRunnerParams{RunnerID: id, HostID: "host", Marker: id}); err != nil {
		t.Fatal(err)
	}
	if err := q.SetDockerRunnerPhase(ctx, sqlc.SetDockerRunnerPhaseParams{RunnerID: id, Phase: "ready"}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateBot(ctx, sqlc.CreateBotParams{ID: "coder", Name: "Coder"}); err != nil {
		t.Fatal(err)
	}
	num, err := q.AllocateTaskNumber(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateTask(ctx, sqlc.CreateTaskParams{ID: "task", BotID: "coder", Title: "Workspace", Number: num, Status: "ready", CreatorKind: "owner", CreatorID: "owner"}); err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO task_docker_provisions (task_id, mode, runner_id) VALUES ('task','create_docker',?)", id)
	if err := runner.CheckRunnerAccess(runner.OwnerWorkdir(ctx, "coder", id), q, "coder", id); !errors.Is(err, runner.ErrRunnerDenied) {
		t.Fatalf("Owner workdir access = %v; want Runner access denied", err)
	}

	s, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: "coder", ChannelKey: "delivery"})
	if err != nil {
		t.Fatal(err)
	}
	exec("UPDATE tasks SET status='in_progress', generation=1, responsible_session_id=? WHERE id='task'", s.ID)
	exec("INSERT INTO task_runner_sessions (task_id, generation, session_id, bot_id) VALUES ('task',1,?,'coder')", s.ID)
	authorized := runner.WithSession(ctx, s.ID)
	for _, target := range []string{id, "task workspace"} {
		if err := runner.CheckRunnerAccess(authorized, q, "coder", target); err != nil {
			t.Fatalf("delivery access to %q: %v", target, err)
		}
	}
	exec("UPDATE tasks SET status='in_review' WHERE id='task'")
	if err := runner.CheckRunnerAccess(authorized, q, "coder", id); err != nil {
		t.Fatalf("access while in review: %v", err)
	}
	exec("UPDATE tasks SET generation=2 WHERE id='task'")
	if err := runner.CheckRunnerAccess(authorized, q, "coder", id); !errors.Is(err, runner.ErrRunnerDenied) {
		t.Fatalf("prior delivery access = %v; want Runner access denied", err)
	}
}

func TestUserTaskDockerWorkdirRejectsParentSegments(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"/home/dex/workspace/../other", "/home/dex/workspace/.."} {
		if err := runner.ValidateTaskDockerConfig(sqlc.CreateTaskDockerProvisionParams{Workdir: dir}); !errors.Is(err, runner.ErrInvalidConfig) {
			t.Errorf("workdir %q: got %v, want invalid config", dir, err)
		}
	}
	if err := runner.ValidateTaskDockerConfig(sqlc.CreateTaskDockerProvisionParams{Workdir: "/home/dex/workspace/notes..old"}); err != nil {
		t.Errorf("literal dots in a directory name: %v", err)
	}
}
