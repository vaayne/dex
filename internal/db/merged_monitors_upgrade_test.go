package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestOwnerKeepsMonitorsAndProcessesWhenStorageMerges checks that the migration carries every timer
// and every command into one monitors table, keeps their fields, and restores both tables on a
// rollback.
func TestOwnerKeepsMonitorsAndProcessesWhenStorageMerges(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	// Given a database from before the merge with five timers and one command in each state.
	path := filepath.Join(t.TempDir(), "control.sqlite")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, raw, migrationFS(t, func(name string) bool {
		return name <= "20261215100000_merge_monitor_and_process_storage.sql"
	}))
	if err != nil {
		t.Fatal(err)
	}
	const before = 20261214170000
	if _, err := provider.UpTo(ctx, before); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('default', 'Dex', 'faux', 'echo', 1)`,
		`INSERT INTO sessions (id, bot_id, channel_key, created_at) VALUES (1, 'default', 'main', 1)`,
		`INSERT INTO submissions (id, session_id, content, status, created_at) VALUES ('src', 1, 'go', 'done', 1)`,
		`INSERT INTO monitors (id, operation_key, bot_id, session_id, root_request_id, source_submission_id,
			chain_depth, due_at, time_zone, prompt, state, created_at, updated_at, check_command, interval_seconds,
			max_runs, runs, expires_at, check_env, check_vault, event_filter) VALUES
			('reminder', 'key-reminder', 'default', 1, 'src', 'src', 0, 500, 'UTC', 'remind me', 'scheduled', 1, 1, '', 0, 1, 0, 0, '{}', 0, ''),
			('check', 'key-check', 'default', 1, 'src', 'src', 1, 500, 'UTC', 'report', 'scheduled', 2, 3, 'printf hi', 60, 3, 1, 0, '{"A":"b"}', 1, ''),
			('event', 'key-event', 'default', 1, 'src', 'src', 0, 500, 'UTC', 'wait', 'scheduled', 4, 4, '', 0, 1, 0, 0, '{}', 0, '{"namespace":"n"}'),
			('fired', 'key-fired', 'default', 1, 'src', 'src', 0, 500, 'UTC', 'old', 'fired', 5, 9, '', 0, 1, 1, 0, '{}', 0, ''),
			('cancelled', 'key-cancelled', 'default', 1, 'src', 'src', 0, 500, 'UTC', 'gone', 'cancelled', 6, 7, '', 0, 1, 0, 0, '{}', 0, '')`,
		`INSERT INTO background_commands (id, call_key, session_id, source_request_id, wake, label, command, cwd,
			output_path, timeout_ms, pid, pgid, process_started_at, state, exit_status, reason, ended_at) VALUES
			('cmd-starting', 'call-starting', 1, 'src', 'none', 'start', 'sleep 60', 'work', '/out/starting.log', NULL, 0, 0, 100, 'starting', NULL, '', NULL),
			('cmd-running', 'call-running', 1, 'src', 'exit', 'run', 'make test', 'work', '/out/running.log', 1800000, 12, 11, 200, 'running', NULL, '', NULL),
			('cmd-exited', 'call-exited', 1, 'src', 'lines', 'lines', 'printf x', '', '/out/exited.log', 300000, 13, 13, 300, 'exited', 0, '', 400),
			('cmd-stopped', 'call-stopped', 1, 'src', 'exit', 'stop', 'sleep 60', 'work', '/out/stopped.log', NULL, 14, 14, 500, 'stopped', NULL, 'stop', 600),
			('cmd-timed-out', 'call-timed-out', 1, 'src', 'none', 'timeout', 'sleep 60', '', '/out/timeout.log', 1000, 15, 15, 700, 'timed_out', NULL, 'timeout', 800),
			('cmd-unknown', 'call-unknown', 1, 'src', 'exit', 'crash', 'sleep 60', '', '/out/unknown.log', NULL, 16, 16, 900, 'unknown', NULL, '', NULL)`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("fixture %q: %v", stmt, err)
		}
	}

	// When the migration runs, every command is a Monitor of kind command and no row is lost.
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := raw.QueryRowContext(ctx, `SELECT count(*) FROM monitors`).Scan(&count); err != nil || count != 11 {
		t.Fatalf("monitors after the merge: %d %v; want 11", count, err)
	}
	if err := raw.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'background_commands'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("background_commands survived the merge: %d %v", count, err)
	}
	for _, tc := range []struct {
		id, kind, state, wake, label, command, cwd, output, reason string
		pid, pgid, started, timeout, exit, runs, ended             int
	}{
		{"cmd-starting", "command", "unknown", "none", "start", "sleep 60", "work", "/out/starting.log", "", 0, 0, 100, 0, 0, 0, 0},
		{"cmd-running", "command", "unknown", "exit", "run", "make test", "work", "/out/running.log", "", 12, 11, 200, 1800000, 0, 0, 0},
		{"cmd-exited", "command", "exited", "lines", "lines", "printf x", "", "/out/exited.log", "", 13, 13, 300, 300000, 0, 1, 400},
		{"cmd-stopped", "command", "stopped", "exit", "stop", "sleep 60", "work", "/out/stopped.log", "stop", 14, 14, 500, 0, 0, 1, 600},
		{"cmd-timed-out", "command", "timed_out", "none", "timeout", "sleep 60", "", "/out/timeout.log", "timeout", 15, 15, 700, 1000, 0, 1, 800},
		{"cmd-unknown", "command", "unknown", "exit", "crash", "sleep 60", "", "/out/unknown.log", "", 16, 16, 900, 0, 0, 0, 0},
	} {
		var kind, state, wake, label, command, cwd, output, reason, operationKey, botID, sourceID string
		var session, pid, pgid, started, runs int
		if err := raw.QueryRowContext(ctx, `SELECT kind, state, wake, label, command, cwd, output_path, reason,
			operation_key, bot_id, source_submission_id, session_id, pid, pgid, process_started_at, runs
			FROM monitors WHERE id = ?`, tc.id).Scan(&kind, &state, &wake, &label, &command, &cwd, &output,
			&reason, &operationKey, &botID, &sourceID, &session, &pid, &pgid, &started, &runs); err != nil {
			t.Fatalf("command %s after the merge: %v", tc.id, err)
		}
		if kind != tc.kind || state != tc.state || wake != tc.wake || label != tc.label ||
			command != tc.command || cwd != tc.cwd || output != tc.output || reason != tc.reason ||
			pid != tc.pid || pgid != tc.pgid || started != tc.started || runs != tc.runs ||
			operationKey != "call-"+tc.id[len("cmd-"):] || botID != "default" || sourceID != "src" || session != 1 {
			t.Fatalf("command %s after the merge: %s %s %s %s %s %s %s %s %s %s %s %d %d %d %d %d",
				tc.id, kind, state, wake, label, command, cwd, output, reason, operationKey, botID, sourceID,
				session, pid, pgid, started, runs)
		}
		var timeout, exit, ended sql.NullInt64
		if err := raw.QueryRowContext(ctx, `SELECT timeout_ms, exit_status, ended_at FROM monitors WHERE id = ?`, tc.id).
			Scan(&timeout, &exit, &ended); err != nil {
			t.Fatal(err)
		}
		if int(timeout.Int64) != tc.timeout || timeout.Valid != (tc.timeout > 0) ||
			int(exit.Int64) != tc.exit || exit.Valid != (tc.id == "cmd-exited") ||
			int(ended.Int64) != tc.ended || ended.Valid != (tc.ended > 0) {
			t.Fatalf("command %s null fields: %+v %+v %+v; want %d %d %d", tc.id, timeout, exit, ended, tc.timeout, tc.exit, tc.ended)
		}
	}
	// A timer keeps its schedule, command, and kind; a trusted Source condition stays an event.
	for _, tc := range []struct {
		id, kind, state, prompt, command, env, eventFilter string
		vault, runs, interval, maxRuns, updated, ended     int
	}{
		{"reminder", "timer", "scheduled", "remind me", "", "{}", "", 0, 0, 0, 1, 1, 0},
		{"check", "timer", "scheduled", "report", "printf hi", `{"A":"b"}`, "", 1, 1, 60, 3, 3, 0},
		{"event", "event", "scheduled", "wait", "", "{}", `{"namespace":"n"}`, 0, 0, 0, 1, 4, 0},
		{"fired", "timer", "fired", "old", "", "{}", "", 0, 1, 0, 1, 9, 9},
		{"cancelled", "timer", "cancelled", "gone", "", "{}", "", 0, 0, 0, 1, 7, 7},
	} {
		var got struct {
			kind, state, prompt, command, env, eventFilter, operationKey string
			vault, runs, interval, maxRuns, updated                      int
		}
		if err := raw.QueryRowContext(ctx, `SELECT kind, state, prompt, command, check_env, event_filter,
			operation_key, check_vault, runs, interval_seconds, max_runs, updated_at FROM monitors WHERE id = ?`, tc.id).
			Scan(&got.kind, &got.state, &got.prompt, &got.command, &got.env, &got.eventFilter, &got.operationKey,
				&got.vault, &got.runs, &got.interval, &got.maxRuns, &got.updated); err != nil {
			t.Fatalf("timer %s after the merge: %v", tc.id, err)
		}
		if got.kind != tc.kind || got.state != tc.state || got.prompt != tc.prompt || got.command != tc.command ||
			got.env != tc.env || got.eventFilter != tc.eventFilter || got.vault != tc.vault || got.runs != tc.runs ||
			got.interval != tc.interval || got.maxRuns != tc.maxRuns || got.updated != tc.updated ||
			got.operationKey != "key-"+tc.id {
			t.Fatalf("timer %s after the merge: %+v", tc.id, got)
		}
		var ended sql.NullInt64
		if err := raw.QueryRowContext(ctx, `SELECT ended_at FROM monitors WHERE id = ?`, tc.id).Scan(&ended); err != nil {
			t.Fatal(err)
		}
		if int(ended.Int64) != tc.ended || ended.Valid != (tc.ended > 0) {
			t.Fatalf("timer %s ended_at: %+v; want %d", tc.id, ended, tc.ended)
		}
	}
	var foreignKeys int
	if err := raw.QueryRowContext(ctx, `SELECT count(*) FROM pragma_foreign_key_check`).Scan(&foreignKeys); err != nil || foreignKeys != 0 {
		t.Fatalf("foreign keys after the merge: %d %v", foreignKeys, err)
	}

	// Then a rollback restores both tables with their own columns.
	if _, err := provider.DownTo(ctx, before); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if err := raw.QueryRowContext(ctx, `SELECT count(*) FROM background_commands`).Scan(&count); err != nil || count != 6 {
		t.Fatalf("background_commands after the rollback: %d %v; want 6", count, err)
	}
	if err := raw.QueryRowContext(ctx, `SELECT count(*) FROM monitors`).Scan(&count); err != nil || count != 5 {
		t.Fatalf("monitors after the rollback: %d %v; want 5", count, err)
	}
	var callKey, label, check string
	var timeout sql.NullInt64
	if err := raw.QueryRowContext(ctx, `SELECT call_key, label, command, timeout_ms FROM background_commands WHERE id = 'cmd-running'`).
		Scan(&callKey, &label, &check, &timeout); err != nil {
		t.Fatal(err)
	}
	if callKey != "call-running" || label != "run" || check != "make test" || timeout.Int64 != 1800000 {
		t.Fatalf("command after the rollback: %s %s %s %+v", callKey, label, check, timeout)
	}
	if err := raw.QueryRowContext(ctx, `SELECT check_command FROM monitors WHERE id = 'check'`).Scan(&check); err != nil || check != "printf hi" {
		t.Fatalf("timer command after the rollback: %s %v", check, err)
	}
}
