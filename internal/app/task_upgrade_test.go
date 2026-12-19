package app_test

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pressly/goose/v3"
	"github.com/recally-io/dex/internal/api"
)

const stopSupersededTaskInputsMigration = "20261218100000_stop_superseded_task_inputs.sql"

func TestUserUpgradeStopsOldTaskInputBeforeRecovery(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "escaped")
	path := filepath.Join(dataDir, "control.sqlite")

	// Given an old database left with a Ready Task, a pending old-generation command, and a
	// native abort marker that had not reconciled before the upgrade.
	entries, err := os.ReadDir("../db/migrations")
	if err != nil {
		t.Fatal(err)
	}
	oldSchema := fstest.MapFS{}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".sql") || name >= stopSupersededTaskInputsMigration {
			continue
		}
		data, err := os.ReadFile(filepath.Join("../db/migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		oldSchema[name] = &fstest.MapFile{Data: data}
	}
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, old, oldSchema)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('default', 'Dex', 'faux', 'bash', 1)`,
		`INSERT INTO sessions (id, bot_id, channel_key, created_at, title, model_provider, model_id, thinking_level, abort_pending) VALUES
			(1, 'default', 'chat:upgrade', 1, 'Task upgrade', 'faux', 'bash', 'off', 1)`,
		`INSERT INTO task_numbers (number) VALUES (1)`,
		`INSERT INTO tasks (id, assignee_bot_id, title, status, number, generation, created_at, updated_at) VALUES
			('upgrade-task', 'default', 'Upgrade delivery', 'ready', 1, 2, 1, 1)`,
		`INSERT INTO task_sessions (task_id, session_id, linked_at) VALUES ('upgrade-task', 1, 1)`,
		`INSERT INTO submissions (id, session_id, content, status, created_at, attachments, origin, source, when_busy, admitted_at, received_at, channel_context) VALUES
			('old-command', 1, 'printf escaped > "` + marker + `"', 'pending', 2, 'null', 'web', 'user', 'followUp', NULL, 2, '{}')`,
		`INSERT INTO task_inputs (submission_id, task_id, generation) VALUES ('old-command', 'upgrade-task', 1)`,
	} {
		if _, err := old.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("fixture %q: %v", stmt, err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	// When Dex starts on that database without any Start or message.
	d := startDex(t, dataDir, "")
	conn := sessionDB(t, d)
	eventually(t, "old command leaves pending", func() (bool, any) {
		var status string
		err := conn.QueryRowContext(t.Context(), `SELECT status FROM submissions WHERE id = 'old-command'`).Scan(&status)
		return err == nil && status != "pending", status
	})
	var status, reason string
	var settled sql.NullInt64
	if err := conn.QueryRowContext(t.Context(), `SELECT status, coalesce(reason, ''), settled_at FROM submissions WHERE id = 'old-command'`).
		Scan(&status, &reason, &settled); err != nil {
		t.Fatal(err)
	}
	markerState := "absent"
	if _, err := os.Stat(marker); err == nil {
		markerState = "present"
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if status != "unanswered" || reason != "stopped" || !settled.Valid || settled.Int64 <= 0 || markerState != "absent" {
		t.Fatalf("upgraded old command = %q/%q/%+v marker %s; want unanswered/stopped without running", status, reason, settled, markerState)
	}
	eventually(t, "old native abort reconciled", func() (bool, any) {
		var aborting int
		err := conn.QueryRowContext(t.Context(), `SELECT abort_pending FROM sessions WHERE id = 1`).Scan(&aborting)
		return err == nil && aborting == 0, aborting
	})
	// Keep the reused Session quiet for the assigned wake.
	d.must(t, http.MethodPut, sessionPath(1, "settings"), map[string]string{
		"provider": "faux", "modelId": "echo", "thinkingLevel": "off",
	}, nil)

	// Then explicit Start reuses the old Session and queues exactly one new assigned wake.
	var started api.TaskSummary
	d.must(t, http.MethodPatch, "/api/tasks/T-1", map[string]string{"status": "in_progress"}, &started)
	if started.ResponsibleSessionId == nil || *started.ResponsibleSessionId != 1 {
		t.Fatalf("Start did not reuse the upgraded Session: %+v", started)
	}
	waitOneCurrentAssignedWake(t, conn, "upgrade-task", 1)
	waitQuiet(t, conn)
	var total, settledAssigned int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*),
		count(*) FILTER (WHERE s.admitted_at IS NOT NULL AND s.status = 'done' AND s.settled_at IS NOT NULL)
		FROM submissions s JOIN task_inputs i ON i.submission_id = s.id
		JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
		WHERE t.id = 'upgrade-task' AND s.session_id = 1 AND s.source = 'task'
		AND instr(s.content, '"reason":"assigned"') > 0`).Scan(&total, &settledAssigned); err != nil {
		t.Fatal(err)
	}
	if total != 1 || settledAssigned != 1 {
		t.Fatalf("current assigned wakes = %d settled, %d total; want exactly one", settledAssigned, total)
	}
	var generation int64
	if err := conn.QueryRowContext(t.Context(), `SELECT i.generation FROM submissions s JOIN task_inputs i ON i.submission_id = s.id
		WHERE s.session_id = 1 AND s.source = 'task' AND instr(s.content, '"reason":"assigned"') > 0`).Scan(&generation); err != nil || generation != 2 {
		t.Fatalf("assigned wake binding generation = %d, %v; want 2", generation, err)
	}
	if err := conn.QueryRowContext(t.Context(), `SELECT status, coalesce(reason, '') FROM submissions WHERE id = 'old-command'`).Scan(&status, &reason); err != nil || status != "unanswered" || reason != "stopped" {
		t.Fatalf("old command changed after Start: %q/%q, %v", status, reason, err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old stopped command ran after Start: marker error %v", err)
	}
}
