package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func TestUserBusyTaskScopedFollowUpWaitsWithoutRetryTimer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "bash")
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	release := filepath.Join(dir, "release")

	// Given an active task-scoped delivery session.
	task, err := tasksvc.New(r.conn, nil).CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "bot",
		Title:         "Busy retry test",
		Status:        tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := task.ResponsibleSessionID.Int64
	if _, err := r.conn.ExecContext(ctx, `UPDATE submissions SET status = 'done', settled_at = 1 WHERE session_id = ?`, sessionID); err != nil {
		t.Fatal(err)
	}
	if err := r.q.SetSessionCwd(ctx, sqlc.SetSessionCwdParams{ID: sessionID, Cwd: dir}); err != nil {
		t.Fatal(err)
	}

	// Queue an owner steer/first turn that holds the session running in bash.
	waitCmd := `printf started > ` + started + `; for i in {1..100}; do test -f ` + release + ` && break; sleep .05; done; printf finished`
	if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "run-1", SessionID: sessionID, Content: waitCmd, Attachments: "null",
		Source: db.SourceUser, Origin: "web", WhenBusy: "steer", CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	// Admit the first turn via reconcileSession so it is tracked in s.waiting.
	if err := r.service.reconcileSession(ctx, sessionID, "run-1"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, err := os.Stat(started); return err == nil })

	// Enqueue a non-user followUp (rewritten to reject by task scoping).
	if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "queued-1", SessionID: sessionID, Content: `printf after`, Attachments: "null",
		Source: db.SourceParent, Origin: "", WhenBusy: "followUp", CreatedAt: 2,
	}); err != nil {
		t.Fatal(err)
	}
	if err := tasksvc.BindInput(ctx, r.q, "queued-1"); err != nil {
		t.Fatal(err)
	}

	// When deliverSession runs while run-1 is active in s.waiting,
	// it must park queued-1 until settlement instead of scheduling a retry timer.
	r.service.deliverSession(ctx, sessionID, "")
	if got := receipt(t, r, "queued-1"); got.Status != "pending" {
		_ = os.WriteFile(release, nil, 0o600)
		awaitReceipt(t, r, "run-1")
		t.Fatalf("queued-1 unexpectedly settled: %+v", got)
	}

	gate := r.service.sessionGate(sessionID)
	r.service.coordinationMu.Lock()
	hasRetryTimer := gate.retry.timer != nil
	r.service.coordinationMu.Unlock()
	if hasRetryTimer {
		// Still clean up the running bash turn before failing.
		_ = os.WriteFile(release, nil, 0o600)
		awaitReceipt(t, r, "run-1")
		t.Fatalf("deliverSession scheduled a retry timer for a busy task-scoped follow-up while run-1 is waiting")
	}

	// Releasing run-1 must wake and settle queued-1 without needing a retry timer.
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := awaitReceipt(t, r, "run-1"); got.Status != "done" {
		t.Fatalf("run-1 receipt = %+v", got)
	}
	runReconciler(t, r)
	waitFor(t, func() bool {
		return receipt(t, r, "queued-1").Status != "pending"
	})
	if got := receipt(t, r, "queued-1"); got.Status != "done" {
		t.Fatalf("queued-1 receipt = %+v, want done", got)
	}
}

func TestUserSignalLiveSkipsDurableChangedCallback(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	var durableCalls, liveCalls int
	r.service.changed = func(int64) { durableCalls++ }
	r.service.ConfigureLiveChanged(func(int64) { liveCalls++ })

	r.service.signalLive(42)
	if liveCalls != 1 || durableCalls != 0 {
		t.Fatalf("signalLive called live=%d durable=%d, want live=1 durable=0", liveCalls, durableCalls)
	}

	r.service.signal(42)
	if liveCalls != 1 || durableCalls != 1 {
		t.Fatalf("signal called live=%d durable=%d, want live=1 durable=1", liveCalls, durableCalls)
	}
}
