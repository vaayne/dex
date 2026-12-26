package session

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
)

func TestUserMonitorScriptWakeOnlyOnChangeAndTerminal(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	if err := r.service.engine.VaultEdit(t.Context(), "bot", "agent", "MONITOR_FIXTURE", new("monitor-vault-fixture")); err != nil {
		t.Fatal(err)
	}
	id, source := taskParent(t, r)
	now := r.service.now()
	r.service.now = func() time.Time { return now }
	cwd := t.TempDir()
	if _, err := r.service.SetProject(t.Context(), "bot", id, cwd); err != nil {
		t.Fatal(err)
	}
	value := filepath.Join(cwd, "reading")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(value, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("waiting")
	// Given a synthetic status file, a relative project path, and a per-check vault reference.
	info, err := r.service.ToolMonitorSet(t.Context(), source, MonitorSetArgs{DelaySeconds: 60, IntervalSeconds: 60, MaxRuns: 10, Prompt: "Read the fixture's status", Command: `case "$MONITOR_FIXTURE" in monitor-vault-*) ;; *) exit 3;; esac; cat ./reading || exit 2; if [ "$(cat ./reading)" = done ]; then exit 10; fi`, Env: map[string]string{"MONITOR_FIXTURE": "vault:MONITOR_FIXTURE"}})
	if err != nil {
		t.Fatal(err)
	}
	row, err := r.q.GetMonitor(t.Context(), strings.TrimPrefix(info.ID, "schedule-"))
	if err != nil || row.CheckEnv != `{"MONITOR_FIXTURE":"vault:MONITOR_FIXTURE"}` {
		t.Fatalf("stored check environment: %s, %v", row.CheckEnv, err)
	}
	for _, want := range []struct {
		reading, outcome string
		event            bool
	}{
		{"waiting", "baseline recorded", false}, {"waiting", "no change", false}, {"updated", "check changed", true}, {"done", "terminal check", true},
	} {
		write(want.reading)
		now = now.Add(time.Minute)
		if err := r.service.FireDueMonitors(t.Context()); err != nil {
			t.Fatal(err)
		}
		got := listedMonitor(t, r, id, info.ID)
		if got.Outcome != want.outcome {
			t.Fatalf("check %d: got %+v, want outcome %q", got.Runs, got, want.outcome)
		}
		eventID := fmt.Sprintf("monitor:%s:%d", strings.TrimPrefix(info.ID, "schedule-"), got.Runs)
		event, err := r.q.GetSubmission(t.Context(), eventID)
		if !want.event && !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("quiet check queued an event: %v", err)
		}
		if want.event {
			if err != nil || event.WhenBusy != "followUp" || strings.Contains(event.Content, want.reading) {
				t.Fatalf("expected a follow-up without raw output: %+v, %v", event, err)
			}
			if err := r.service.admit(t.Context(), taskInput(t, r, eventID)); err != nil {
				t.Fatal(err)
			}
			awaitReceipt(t, r, eventID)
			if receipt, err := r.q.GetSubmission(t.Context(), eventID); err != nil || receipt.Status != "done" {
				t.Fatalf("native receipt: %+v, %v", receipt, err)
			}
		}
	}
	now = now.Add(time.Hour)
	if err := r.service.FireDueMonitors(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := listedMonitor(t, r, id, info.ID); got.State != "fired" || got.Runs != 4 {
		t.Fatalf("terminal check did not stop: %+v", got)
	}
}

func TestUserMonitorInjectsVaultValuesAddedAfterScheduling(t *testing.T) {
	t.Parallel()
	// Given a repeating Monitor that opts in before the user adds the secret.
	r := startNative(t, "echo")
	id, source := taskParent(t, r)
	now := r.service.now()
	r.service.now = func() time.Time { return now }
	const secret = "late-monitor-vault-fixture"
	command := fmt.Sprintf(`if test "$(printf %%s "$DEX_LATE_FIXTURE" | shasum -a 256 | cut -d ' ' -f 1)" = %x; then exit 10; fi`, sha256.Sum256([]byte(secret)))
	info, err := r.service.ToolMonitorSet(t.Context(), source, MonitorSetArgs{
		DelaySeconds: 60, IntervalSeconds: 60, MaxRuns: 2, Prompt: "Check the fixture", Command: command, Vault: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.bots.VaultEdit(t.Context(), "bot", "agent", "DEX_LATE_FIXTURE", new(secret)); err != nil {
		t.Fatal(err)
	}

	// When the first check runs before the reload, then it does not see the secret on disk.
	now = now.Add(time.Minute)
	if err := r.service.FireDueMonitors(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := listedMonitor(t, r, id, info.ID); got.State != "scheduled" || got.Outcome != "baseline recorded" {
		t.Fatalf("check before reload: %+v", got)
	}

	// When the Bot reloads, then the next check sees the exact secret and exits with status 10.
	if err := r.service.ReloadExtensions(t.Context(), "bot"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if err := r.service.FireDueMonitors(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := listedMonitor(t, r, id, info.ID); got.State != "fired" || got.Outcome != "terminal check" || got.Runs != 2 {
		t.Fatalf("check after reload: %+v", got)
	}
	row, err := r.q.GetMonitor(t.Context(), strings.TrimPrefix(info.ID, "schedule-"))
	if err != nil || row.CheckVault != 1 || row.CheckEnv != "{}" || row.Command != command || strings.Contains(fmt.Sprintf("%+v", row), secret) {
		t.Fatalf("stored Monitor: %+v, %v", row, err)
	}
}

func TestUserMonitorStopsAtEitherLimitAndShowsCheckFailures(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	id, source := taskParent(t, r)
	now := r.service.now()
	r.service.now = func() time.Time { return now }
	cases := []struct {
		key, state, outcome, cmd string
		max, runs                int
		expiry                   time.Duration
	}{
		{key: "count", max: 2, runs: 2, state: "fired", outcome: "prompt queued"},
		{key: "age", max: 3, runs: 1, expiry: 90 * time.Second, state: "expired", outcome: "time limit reached", cmd: `printf ready`},
		{key: "exit", max: 3, runs: 1, state: "cancelled", outcome: "check failed: check exited with code 3", cmd: `exit 3`},
	}
	ids := make(map[string]string)
	for _, c := range cases {
		source.Key = c.key
		args := MonitorSetArgs{DelaySeconds: 60, IntervalSeconds: 60, MaxRuns: c.max, Prompt: "bounded check", Command: c.cmd}
		if c.expiry != 0 {
			args.ExpiresAt = now.Add(c.expiry).Format(time.RFC3339Nano)
		}
		info, err := r.service.ToolMonitorSet(t.Context(), source, args)
		if err != nil {
			t.Fatal(err)
		}
		ids[c.key] = info.ID
	}
	for range 3 {
		now = now.Add(time.Minute)
		if err := r.service.FireDueMonitors(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range cases {
		got := listedMonitor(t, r, id, ids[c.key])
		if got.State != c.state || got.Outcome != c.outcome || got.Runs != c.runs {
			t.Errorf("%s: got %+v", c.key, got)
		}
	}
}

func TestUserCancelsMonitorDuringSyntheticCheck(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	id, source := taskParent(t, r)
	now := r.service.now()
	r.service.now = func() time.Time { return now }
	cwd := t.TempDir()
	if _, err := r.service.SetProject(t.Context(), "bot", id, cwd); err != nil {
		t.Fatal(err)
	}
	args := MonitorSetArgs{DelaySeconds: 60, MaxRuns: 1, Prompt: "wait for fixture", Command: `printf test > started; for i in {1..100}; do test -f release && break; sleep .05; done; exit 10`}
	// A real shell waits on a private synthetic fixture for a bounded duration.
	info, err := r.service.ToolMonitorSet(t.Context(), source, args)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- r.service.FireDueMonitors(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Logf("monitor stopped during cleanup: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("monitor did not stop")
		}
	})
	waitFor(t, func() bool { _, err := os.Stat(filepath.Join(cwd, "started")); return err == nil })
	got, err := r.service.StopMonitor(t.Context(), "bot", id, info.ID)
	if err != nil || got.State != "cancelled" {
		t.Fatalf("cancel: %+v, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		done <- err
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("bounded check did not finish after fixture release")
	}
	if _, err := r.q.GetSubmission(t.Context(), fmt.Sprintf("monitor:%s:1", strings.TrimPrefix(info.ID, "schedule-"))); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cancelled check enqueued a result: %v", err)
	}
}

func TestUserMonitorOfflineEnvironmentDoesNotRunLocally(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	id, source := taskParent(t, r)
	now := r.service.now()
	r.service.now = func() time.Time { return now }
	if _, err := r.q.CreateRunner(t.Context(), sqlc.CreateRunnerParams{ID: "offline", Name: "Disconnected fixture", Kind: "runner", Config: `{}`, CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.ExecContext(t.Context(), `UPDATE sessions SET runner_id = 'offline' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	info, err := r.service.ToolMonitorSet(t.Context(), source, MonitorSetArgs{DelaySeconds: 60, Prompt: "check fixture", Command: `exit 10`})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if err := r.service.FireDueMonitors(t.Context()); err != nil {
		t.Fatal(err)
	}
	status := listedMonitor(t, r, id, info.ID)
	if status.State != "cancelled" || !strings.Contains(status.Outcome, "offline") {
		t.Fatalf("offline monitor fell back or did not report failure: %+v", status)
	}
}

func listedMonitor(t *testing.T, r *nativeTest, id int64, monitor string) MonitorInfo {
	t.Helper()
	list, err := r.service.ListMonitors(t.Context(), "bot", id)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range list {
		if item.ID == monitor {
			return item
		}
	}
	t.Fatalf("monitor %s not listed: %+v", monitor, list)
	return MonitorInfo{}
}

func TestUserMonitorQueuesWithoutSteeringAndWithdrawsOnCancel(t *testing.T) {
	t.Parallel()
	r := startNative(t, "bash")
	id, source := taskParent(t, r)
	now := r.service.now()
	r.service.now = func() time.Time { return now }
	cwd := t.TempDir()
	if _, err := r.service.SetProject(t.Context(), "bot", id, cwd); err != nil {
		t.Fatal(err)
	}
	info, err := r.service.ToolMonitorSet(t.Context(), source, MonitorSetArgs{DelaySeconds: 60, IntervalSeconds: 60, MaxRuns: 2, Prompt: "synthetic queued follow-up"})
	if err != nil {
		t.Fatal(err)
	}
	// Given Bash is blocked on a private fixture with a bounded loop.
	if _, err := r.service.Send(t.Context(), "bot", MainKey, Message{ID: "busy-run", Content: `printf started > started; for i in {1..100}; do test -f release && break; sleep .05; done; printf finished`}); err != nil {
		t.Fatal(err)
	}
	if err := r.service.admit(t.Context(), taskInput(t, r, "busy-run")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, err := os.Stat(filepath.Join(cwd, "started")); return err == nil })
	// When the monitor fires and is admitted while the first turn remains active.
	now = now.Add(time.Minute)
	if err := r.service.FireDueMonitors(t.Context()); err != nil {
		t.Fatal(err)
	}
	event := "monitor:" + strings.TrimPrefix(info.ID, "schedule-") + ":1"
	if err := r.service.admit(t.Context(), taskInput(t, r, event)); err != nil {
		t.Fatal(err)
	}
	// The event is ordered as a separate native follow-up, not part of the first run.
	got, err := r.q.GetSubmission(t.Context(), event)
	if err != nil || !got.AdmittedAt.Valid || got.Status != "pending" || got.WhenBusy != "followUp" {
		t.Fatalf("not a native follow-up: %+v, %v", got, err)
	}
	// A second event commits to control while the first is still queued natively.
	now = now.Add(time.Minute)
	if err := r.service.FireDueMonitors(t.Context()); err != nil {
		t.Fatal(err)
	}
	second := "monitor:" + strings.TrimPrefix(info.ID, "schedule-") + ":2"
	if _, err := r.service.StopMonitor(t.Context(), "bot", id, info.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{event, second} {
		receipt, err := r.q.GetSubmission(t.Context(), id)
		if err != nil || receipt.Status != "unanswered" || receipt.Reason.String != "withdrawn" || receipt.Answer.Valid {
			t.Fatalf("queued follow-up was not withdrawn: %+v, %v", receipt, err)
		}
	}
	if err := os.WriteFile(filepath.Join(cwd, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	awaitReceipt(t, r, "busy-run")
	if receipt, err := r.q.GetSubmission(t.Context(), "busy-run"); err != nil || receipt.Status != "done" {
		t.Fatalf("cancellation also stopped the busy turn: %+v, %v", receipt, err)
	}
}

func TestUserMonitorDoesNotFollowAChangedProject(t *testing.T) {
	for _, inherited := range []bool{false, true} {
		t.Run(fmt.Sprintf("inherited=%t", inherited), func(t *testing.T) {
			t.Parallel()
			r := startNative(t, "echo")
			id, source := taskParent(t, r)
			now := r.service.now()
			r.service.now = func() time.Time { return now }
			setDirectory := func() error {
				if inherited {
					_, err := r.conn.ExecContext(t.Context(), "UPDATE bots SET cwd=? WHERE id='bot'", t.TempDir())
					return err
				}
				_, err := r.service.SetProject(t.Context(), "bot", id, t.TempDir())
				return err
			}
			if err := setDirectory(); err != nil {
				t.Fatal(err)
			}
			info, err := r.service.ToolMonitorSet(t.Context(), source, MonitorSetArgs{DelaySeconds: 60, Command: `exit 10`, Prompt: "synthetic project check"})
			if err != nil {
				t.Fatal(err)
			}
			// This is the same native session, but a later command would use a different directory.
			if err := setDirectory(); err != nil {
				t.Fatal(err)
			}
			now = now.Add(time.Minute)
			if err := r.service.FireDueMonitors(t.Context()); err != nil {
				t.Fatal(err)
			}
			got := listedMonitor(t, r, id, info.ID)
			if got.State != "cancelled" || got.Outcome != "monitor target is no longer valid" || got.Runs != 0 {
				t.Fatalf("monitor followed a project change: %+v", got)
			}
		})
	}
}

func TestUserEventMonitorKeepsTimelyMatchAfterDeadline(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"late claim", "late settlement", "unmatched", "cancelled"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := startNative(t, "echo")
			ctx := t.Context()
			seedEventSubscription(t, r)
			sessionID, source := taskParent(t, r)
			now := time.Now()
			r.service.now = func() time.Time { return now }
			deadline := now.Add(time.Hour)

			// Given a Monitor with a deadline and, unless unmatched, a recorded Event.
			info, err := r.service.ToolMonitorSet(ctx, source, MonitorSetArgs{Event: &EventMonitorArgs{
				Namespace: "source:fixture", ObjectType: "pull", ObjectKey: "1",
				EventType: "check_suite.passed", Revision: "head", DeadlineAt: deadline.UnixMilli(),
			}})
			if err != nil {
				t.Fatal(err)
			}
			id := strings.TrimPrefix(info.ID, "schedule-")
			wantState := "fired"
			if name == "unmatched" {
				wantState = "expired"
			} else {
				receipt, err := event.New(r.conn, nil).Accept(ctx, event.Event{
					SubscriptionID: "fixture", BotID: "bot", ReceiptKey: "pass", ChangeKey: "pass",
					Type: "check_suite.passed", Revision: "head", Objects: []event.Object{{Type: "pull", Key: "1"}},
					OccurredAt: now.UnixMilli(), TrustedMonitor: true,
				})
				if err != nil {
					t.Fatal(err)
				}
				row, err := r.q.GetMonitor(ctx, id)
				if err != nil || row.MatchedEventID.String != receipt.EventID {
					t.Fatalf("Monitor did not record the match before the deadline: %+v, %v", row, err)
				}
				now = time.UnixMilli(row.DueAt)
			}
			if name == "cancelled" {
				if _, err := r.service.ToolMonitorStop(ctx, source, info.ID); err != nil {
					t.Fatal(err)
				}
				wantState = "cancelled"
			}

			// When dispatch starts late or crosses the deadline before settlement.
			if name == "late settlement" {
				row, _, err := r.service.claimMonitor(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				now = deadline.Add(time.Second)
				if err := r.service.finishMonitor(ctx, row, monitorResult{}); err != nil {
					t.Fatal(err)
				}
			} else {
				now = deadline.Add(time.Second)
				if err := r.service.FireDueMonitors(ctx); err != nil {
					t.Fatal(err)
				}
			}

			// Then a timely match wakes the Session, while expiry and Stop stay quiet.
			got := listedMonitor(t, r, sessionID, info.ID)
			if got.State != wantState {
				t.Errorf("Monitor state = %q, want %q (outcome %q)", got.State, wantState, got.Outcome)
			}
			wake, err := r.q.GetSubmission(ctx, "monitor:"+id+":1")
			if wantState == "fired" {
				if err != nil || !strings.Contains(wake.Content, "[Event observed:") {
					t.Errorf("missing Event wake: %+v, %v", wake, err)
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				t.Errorf("Monitor queued a wake in state %q: %+v, %v", wantState, wake, err)
			}
		})
	}
}
