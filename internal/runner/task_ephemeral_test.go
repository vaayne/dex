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

func TestUserTaskRunnerRefusesUnreadyAndRetiredLeases(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlc.New(conn)
	manager := NewManager(ManagerConfig{DataDir: dir, Queries: q, DB: conn})
	defer manager.Close(ctx)
	d := manager.Docker()

	const id = "docker-11111111111111111111111111111111"
	const host = "host"
	const task = "task"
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
	lease := sqlc.CreateTaskRunnerLeaseParams{TaskID: task, RunnerID: id, Generation: 1}
	if n, err := q.CreateTaskRunnerLease(ctx, lease); err != nil || n != 1 {
		t.Fatalf("reserve lease = %d, %v", n, err)
	}

	// A concurrent Ensure sees the reservation while Docker is still creating it.
	// Canceling the wait must leave the reservation available to the first caller.
	waiting, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if row, err := d.EnsureTaskRunner(waiting, task, 1); !errors.Is(err, ErrDockerUnavailable) || !errors.Is(err, context.DeadlineExceeded) || row.Phase == "ready" {
		t.Fatalf("Ensure with in-flight create returned %+v, %v", row, err)
	}
	if _, err := q.CreateBot(ctx, sqlc.CreateBotParams{ID: bot, Name: bot, RunnerID: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO tasks (id, number, title, assignee_bot_id, generation, created_at, updated_at, status)
 VALUES (?, 1, 'Delivery', ?, 1, 0, 0, 'in_progress')`, task, bot); err != nil {
		t.Fatal(err)
	}
	if err := q.CreateTaskEphemeralConfig(ctx, sqlc.CreateTaskEphemeralConfigParams{TaskID: task, Workdir: "/home/dex/workspace"}); err != nil {
		t.Fatal(err)
	}
	if err := q.SetDockerRunnerPhase(ctx, sqlc.SetDockerRunnerPhaseParams{RunnerID: id, Phase: "ready"}); err != nil {
		t.Fatal(err)
	}
	for _, attempt := range []context.Context{ctx, OwnerWorkdir(ctx, bot, id), WithSession(ctx, 100)} {
		if err := CheckRunnerAccess(attempt, q, bot, id); !errors.Is(err, ErrRunnerDenied) {
			t.Fatalf("Runner access without a grant: %v", err)
		}
	}
	// The review deadline can outlive a transition back to active delivery.
	now := time.Now()
	if _, err := conn.ExecContext(ctx, "UPDATE task_runner_leases SET review_deadline = ?", now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := d.beginDestroyAt(ctx, id, false, now, nil); !errors.Is(err, ErrDockerConflict) {
		t.Fatalf("stale review sweep after rework = %v", err)
	}
	if row, err := q.GetDockerRunner(ctx, id); err != nil || row.Phase != "ready" {
		t.Fatalf("Runner after stale review sweep = %+v, %v", row, err)
	}
	if _, err := conn.ExecContext(ctx, "UPDATE tasks SET status = 'in_review' WHERE id = ?", task); err != nil {
		t.Fatal(err)
	}
	if err := d.ReapTaskRunners(ctx, now); err != nil {
		t.Fatal(err)
	}
	if row, err := q.GetDockerRunner(ctx, id); err != nil || row.Phase != "ready" {
		t.Fatalf("reap retired an offline Runner without an activity record: %+v, %v", row, err)
	}
	// A failed create or a forced cleanup retires its exact lease immediately.
	if err := d.Destroy(ctx, "owner", id); !errors.Is(err, ErrDockerUnavailable) {
		t.Fatalf("destroy with offline host = %v", err)
	}
	if _, err := q.TaskRunnerLeaseByRunner(ctx, id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("retired Runner still holds lease: %v", err)
	}
	if _, err := d.waitTaskRunner(ctx, id); !errors.Is(err, ErrDockerUnavailable) {
		t.Fatalf("wait on a retired reservation = %v", err)
	}
}
