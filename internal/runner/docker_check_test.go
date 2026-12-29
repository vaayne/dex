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
	if _, err := m.Docker().CheckHost(ctx, "missing-host", ""); !errors.Is(err, sql.ErrNoRows) {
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

	check, err := m.Docker().CheckHost(ctx, hostID, "")
	if err != nil {
		t.Fatalf("CheckHost(offline) err = %v", err)
	}
	if check.Ready || check.Online || check.LinuxAgent || check.RootlessDocker || check.ImagePresent || !check.Configured || check.Paired {
		t.Fatalf("CheckHost(offline) = %+v; want configured=true, paired=false, online=false", check)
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

	// Disable back to Direct succeeds when no instances or active pinned tasks exist.
	if err := m.Docker().Disable(ctx, hostID); err != nil {
		t.Fatalf("Disable(clean) err = %v", err)
	}

	// Converting an already-paired offline Runner back to Docker-only must fail until online.
	if err := m.Docker().Configure(ctx, hostID, imageID, "https://dex.example.org"); !errors.Is(err, ErrDockerConflict) {
		t.Fatalf("Configure(paired offline) = %v; want ErrDockerConflict", err)
	}

	// Converting a Runner with an existing Bot binding must report blockers and refuse conversion.
	const boundHostID = "bound-linux-host"
	if _, err := q.CreateRunner(ctx, sqlc.CreateRunnerParams{
		ID: boundHostID, Name: "Bound Host", Kind: "runner", Config: "{}",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateBot(ctx, sqlc.CreateBotParams{ID: "bot-bound", Name: "Bound Bot", RunnerID: boundHostID}); err != nil {
		t.Fatal(err)
	}
	boundCheck, err := m.Docker().CheckHost(ctx, boundHostID, imageID)
	if err != nil {
		t.Fatalf("CheckHost(bound) err = %v", err)
	}
	if boundCheck.Ready || len(boundCheck.Blockers) == 0 {
		t.Fatalf("CheckHost(bound) = %+v; want blockers for bound bot", boundCheck)
	}
	if err := m.Docker().Configure(ctx, boundHostID, imageID, "https://dex.example.org"); !errors.Is(err, ErrDockerConflict) {
		t.Fatalf("Configure(bound) = %v; want ErrDockerConflict", err)
	}

	// Database trigger blocks ordinary pending submissions targeting a Docker-only host.
	const blockedHostID = "docker-only-trigger-host"
	if _, err := q.CreateRunner(ctx, sqlc.CreateRunnerParams{
		ID: blockedHostID, Name: "Docker Only", Kind: "runner", Config: "{}",
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.Docker().Configure(ctx, blockedHostID, imageID, "https://dex.example.org"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO sessions (id, bot_id, channel_key, title, runner_id, created_at) VALUES (9001, 'bot-bound', 'chat:test-docker-host', 'Test', ?, 1)`, blockedHostID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO submissions (id, session_id, source, content, status, created_at) VALUES ('sub-docker-host-1', 9001, 'user', 'hi', 'pending', 1)`); err == nil {
		t.Fatal("expected trigger to reject pending submission targeting Docker-only management host")
	}

	// Active pinned Task prevents disabling Docker-only mode and offline pinned host fails without reassignment.
	if _, err := conn.ExecContext(ctx, `INSERT INTO tasks (id, number, title, assignee_bot_id, generation, created_at, updated_at, status) VALUES ('task-pin-1', 42, 'Pinned Task', 'bot-bound', 1, 1, 1, 'ready')`); err != nil {
		t.Fatal(err)
	}
	if err := q.CreateTaskEphemeralConfig(ctx, sqlc.CreateTaskEphemeralConfigParams{
		TaskID: "task-pin-1", Workdir: "/home/dex/workspace", HostID: blockedHostID,
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.Docker().Disable(ctx, blockedHostID); !errors.Is(err, ErrDockerConflict) {
		t.Fatalf("Disable(active pinned task) = %v; want ErrDockerConflict", err)
	}
	if _, err := m.Docker().EnsureTaskRunner(ctx, "task-pin-1", 1); !errors.Is(err, ErrDockerUnavailable) {
		t.Fatalf("EnsureTaskRunner(offline pinned host) = %v; want ErrDockerUnavailable", err)
	}

	// Regression: a Runner with existing ordinary Session history must not silently convert to Docker-only.
	const sessionHistoryHost = "session-history-host"
	if _, err := q.CreateRunner(ctx, sqlc.CreateRunnerParams{
		ID: sessionHistoryHost, Name: "Session History Host", Kind: "runner", Config: "{}",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO sessions (id, bot_id, channel_key, title, runner_id, created_at) VALUES (9002, 'bot-bound', 'chat:history-runner', 'History', ?, 1)`, sessionHistoryHost); err != nil {
		t.Fatal(err)
	}
	if err := m.Docker().Configure(ctx, sessionHistoryHost, imageID, "https://dex.example.org"); !errors.Is(err, ErrDockerConflict) {
		t.Fatalf("Configure(session history) = %v; want ErrDockerConflict", err)
	}

	// Regression: concurrent work submitted while Configure is paused before atomic commit must cause ErrDockerConflict
	// without disturbing the in-flight ordinary submission.
	const concurrentHost = "concurrent-convert-host"
	if _, err := q.CreateRunner(ctx, sqlc.CreateRunnerParams{
		ID: concurrentHost, Name: "Concurrent Convert Host", Kind: "runner", Config: "{}",
	}); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	m.Docker().beforeConfigureCommit = func(context.Context) {
		close(entered)
		<-release
	}
	defer func() { m.Docker().beforeConfigureCommit = nil }()

	errCh := make(chan error, 1)
	go func() {
		errCh <- m.Docker().Configure(ctx, concurrentHost, imageID, "https://dex.example.org")
	}()
	<-entered
	if _, err := conn.ExecContext(ctx, `INSERT INTO sessions (id, bot_id, channel_key, title, runner_id, created_at) VALUES (9003, 'bot-bound', 'chat:concurrent-work', 'Work', ?, 1)`, concurrentHost); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO submissions (id, session_id, source, content, status, created_at) VALUES ('sub-concurrent-1', 9003, 'user', 'keep running', 'pending', 1)`); err != nil {
		t.Fatal(err)
	}
	close(release)

	if err := <-errCh; !errors.Is(err, ErrDockerConflict) {
		t.Fatalf("Configure(concurrent work arrived) = %v; want ErrDockerConflict", err)
	}
	var status string
	if err := conn.QueryRowContext(ctx, `SELECT status FROM submissions WHERE id = 'sub-concurrent-1'`).Scan(&status); err != nil || status != "pending" {
		t.Fatalf("concurrent submission status = %q, %v; want pending untouched", status, err)
	}
}
