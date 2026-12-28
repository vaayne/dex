package session

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	tasksvc "github.com/vaayne/dex/internal/task"
)

const testDockerID = "docker-11111111111111111111111111111111"

func TestUserQueuedTurnSettlesAfterDockerRunnerIsDestroyed(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	id, source := taskParent(t, r)
	if _, err := r.q.CreateRunner(ctx, sqlc.CreateRunnerParams{ID: testDockerID, Name: "Workspace", Kind: "runner", Config: "{}"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.ExecContext(ctx, "UPDATE sessions SET runner_id = ? WHERE id = ?", testDockerID, id); err != nil {
		t.Fatal(err)
	}
	if err := r.q.RemoveDockerRunnerRegistration(ctx, testDockerID); err != nil {
		t.Fatal(err)
	}

	if err := r.service.admit(ctx, taskInput(t, r, source.SourceRequestID)); err != nil {
		t.Fatalf("queued admission returned a retryable error: %v", err)
	}
	row := receipt(t, r, source.SourceRequestID)
	if row.Status != "unanswered" || !strings.Contains(row.Reason.String, "runner not found") || row.AdmittedAt.Valid {
		t.Fatalf("queued receipt after destruction: %+v", row)
	}
}

func TestUserAdmittedCLITurnSettlesWhenWorkspaceGrantIsRevokedBeforeReconnect(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	id, source := taskParent(t, r)
	task, err := tasksvc.New(r.conn, nil).CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{Title: "Build", AssigneeBotID: "bot"})
	if err != nil {
		t.Fatal(err)
	}
	write := func(query string, args ...any) {
		t.Helper()
		if _, err := r.conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	write(`INSERT INTO runners (id, name, kind, config, created_at, updated_at) VALUES
		('host', 'Host', 'runner', '{}', 0, 0), (?, 'Workspace', 'runner', '{}', 0, 0)`, testDockerID)
	write("INSERT INTO docker_runner_hosts (runner_id, image_id, origin) VALUES ('host', '', '')")
	write("INSERT INTO docker_runners (runner_id, host_id, marker, phase, stop_reason) VALUES (?, 'host', 'workspace', 'ready', 'idle')", testDockerID)
	write("INSERT INTO task_docker_provisions (task_id, mode, runner_id) VALUES (?, 'create_docker', ?)", task.ID, testDockerID)
	write("UPDATE tasks SET status = 'in_progress', generation = 1, responsible_session_id = ? WHERE id = ?", id, task.ID)
	write("INSERT INTO task_runner_sessions (task_id, generation, session_id, bot_id) VALUES (?, 1, ?, 'bot')", task.ID, id)
	if err := runner.CheckRunnerAccess(runner.WithSession(ctx, id), r.q, "bot", testDockerID); err != nil {
		t.Fatalf("workspace access before revocation: %v", err)
	}
	if err := r.service.markAdmitted(ctx, source.SourceRequestID); err != nil {
		t.Fatal(err)
	}
	write("UPDATE task_runner_sessions SET revoked_at = 1 WHERE task_id = ? AND session_id = ?", task.ID, id)
	manager := runner.NewManager(runner.ManagerConfig{DB: r.conn, Queries: r.q, DataDir: r.dir})
	t.Cleanup(func() { _ = manager.Close(context.Background()) })
	r.service.ConfigureDockerRunners(manager.Docker())

	reconnect, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	request := engine.CLIRequest{
		Ref:       engine.Ref{BotID: "bot", ID: source.ConversationID},
		RequestID: source.SourceRequestID,
		Target:    &engine.CLITarget{RunnerID: testDockerID, CliRunnerID: runner.LocalID},
	}
	answer, failure := r.service.RunCLITurn(reconnect, request, engine.CLIStream{})
	if answer != "" || !strings.Contains(failure, "runner access denied") {
		t.Fatalf("CLI returned %q, %q after revocation", answer, failure)
	}
	attempt, err := r.q.GetCliAttempt(ctx, source.SourceRequestID)
	if err != nil || attempt.Failure.String != failure || attempt.Unsent != 0 || attempt.ProviderID != "" {
		t.Fatalf("CLI attempt did not settle without dispatch: %+v, %v", attempt, err)
	}
	if r.service.sessionGate(id).turnOffline.Load() {
		t.Fatal("revoked CLI turn still waiting for the Runner")
	}
}
