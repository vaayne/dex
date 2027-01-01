package db_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserKeepsLegacyTaskReceiptsWithoutGrantingDelivery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	m, err := goose.NewProvider(goose.DialectSQLite3, old, migrationFS(t, func(name string) bool {
		return name <= "20261212080000_remove_archive.sql"
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('assignee', 'Assignee', 'faux', 'echo', 1)`,
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('executor', 'Executor', 'faux', 'echo', 1)`,
		`INSERT INTO sessions (id, bot_id, channel_key, created_at) VALUES (1, 'assignee', 'main', 1)`,
		`INSERT INTO task_numbers (number) VALUES (99), (100)`,
		`INSERT INTO tasks (id, assignee_bot_id, title, status, number, created_at, updated_at) VALUES
			('old-active', 'assignee', 'Ambiguous delivery', 'in_progress', 99, 1, 1),
			('old-ready', 'assignee', 'Not started', 'ready', 100, 1, 1)`,
		`INSERT INTO submissions (id, session_id, content, status, created_at, kind) VALUES
			('legacy-wake', 1, '{"items":[{"taskKey":"T-99","reason":"assigned"}]}', 'pending', 1, 'task_wake')`,
		`INSERT INTO task_inputs (submission_id, task_id) VALUES ('legacy-wake', 'old-active')`,
		`INSERT INTO task_wake_admission_snapshots (submission_id, content) VALUES
			('legacy-wake', '{"items":[{"taskKey":"T-99","reason":"assigned"}]}')`,
	} {
		if _, err := old.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("fixture %q: %v", stmt, err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)
	for _, tc := range []struct{ id, reason string }{{"old-active", "legacy_scope_unknown"}, {"old-ready", ""}} {
		tsk, err := q.GetTask(ctx, tc.id)
		if err != nil || tsk.AttentionReason != tc.reason || tsk.ResponsibleSessionID.Valid || tsk.NextCheckAt.Valid {
			t.Fatalf("upgrade activated %s without an Owner action: %+v, %v", tc.id, tsk, err)
		}
	}
	if _, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: "legacy-wake", SessionID: 1}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("legacy input became an authority: %v", err)
	}
	// The admission snapshot becomes the frozen content of the wake itself.
	wake, err := q.GetSubmission(ctx, "legacy-wake")
	if err != nil || wake.Source != db.SourceTask || !wake.AdmittedAt.Valid || wake.Content != `{"items":[{"taskKey":"T-99","reason":"assigned"}]}` {
		t.Fatalf("upgrade lost the original snapshot: %+v, %v", wake, err)
	}
	// The first reassignment pins the pre-upgrade identity, including across restart.
	if _, err := q.UpdateTaskRoles(ctx, sqlc.UpdateTaskRolesParams{ID: "old-ready", AssigneeBotID: "executor"}); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	got, err := sqlc.New(reopened).GetTask(ctx, "old-ready")
	if err != nil || got.OwnerBotID.String != "assignee" || got.AssigneeBotID != "executor" {
		t.Fatalf("upgraded roles: %+v, %v", got, err)
	}
}
