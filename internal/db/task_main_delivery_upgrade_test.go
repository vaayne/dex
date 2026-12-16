package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
)

func TestUserUpgradesToMainDeliveryAndDropsReviewerKind(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })

	// Given a database from before 20261216090300_task_main_delivery.sql with:
	// - in_progress Tasks with retired attention_reason values and responsible sessions,
	// - an in_progress Task with legacy_scope_unknown (must stay untouched),
	// - an in_review Task with reviewer_kind = 'owner' (must stay in_review),
	// - an unsent task-progress outbox row and a non-progress outbox row.
	m, err := goose.NewProvider(goose.DialectSQLite3, old, migrationFS(t, func(name string) bool {
		return name < "20261216090300_task_main_delivery.sql"
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('assignee', 'Assignee', 'faux', 'echo', 1)`,
		`INSERT INTO telegram_settings (bot_id, token, allowed_users) VALUES ('assignee', '123:fixture', '42')`,
		`INSERT INTO sessions (id, bot_id, channel_key, title, created_at) VALUES
			(10, 'assignee', 'chat:10', 's10', 1),
			(11, 'assignee', 'chat:11', 's11', 1),
			(12, 'assignee', 'chat:12', 's12', 1),
			(13, 'assignee', 'chat:13', 's13', 1)`,
		`INSERT INTO task_numbers (number) VALUES (1), (2), (3), (4), (5)`,
		`INSERT INTO tasks (id, assignee_bot_id, reviewer_kind, title, status, number, responsible_session_id, attention_reason, next_check_at, created_at, updated_at) VALUES
			('retired-recovery', 'assignee', 'owner', 'Recovery exhausted', 'in_progress', 1, 10, 'recovery_exhausted', NULL, 1, 1),
			('retired-stalled', 'assignee', '', 'Queued stalled', 'in_progress', 2, 11, 'queued_stalled', 900, 1, 1),
			('retired-no-session', 'assignee', '', 'No session', 'in_progress', 3, NULL, 'delayed', 900, 1, 1),
			('legacy', 'assignee', '', 'Legacy unknown', 'in_progress', 4, 12, 'legacy_scope_unknown', NULL, 1, 1),
			('in-review', 'assignee', 'owner', 'Owner review', 'in_review', 5, 13, '', NULL, 1, 1)`,
		`INSERT INTO outbox_messages (id, event_id, bot_id, session_id, kind, peer, channel_context, topic_key, status, rendered_message, created_at) VALUES
			('ob-progress', 'ev-1', 'assignee', 10, 'proactive', 'telegram:42', '{"accountId":"123"}', 'task-progress:retired-recovery:1', 'pending', '', 1),
			('ob-rendered', 'ev-2', 'assignee', 11, 'proactive', 'telegram:42', '{"accountId":"123"}', 'task-progress:retired-stalled:1', 'pending', 'already rendered', 1),
			('ob-other', 'ev-3', 'assignee', 12, 'proactive', 'telegram:42', '{"accountId":"123"}', 'other:1', 'pending', '', 1)`,
	} {
		if _, err := old.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("fixture %q: %v", stmt, err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	// When Dex opens the database and applies the migration.
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	// Then retired reasons with a responsible session are cleared and scheduled for immediate reconcile.
	q := sqlc.New(conn)
	for _, id := range []string{"retired-recovery", "retired-stalled"} {
		task, err := q.GetTask(ctx, id)
		if err != nil || task.AttentionReason != "" || !task.NextCheckAt.Valid || task.NextCheckAt.Int64 != 0 {
			t.Fatalf("Task %s after upgrade = %+v, %v; want cleared attention_reason and next_check_at = 0", id, task, err)
		}
	}
	// Task without a responsible session stays untouched.
	if task, err := q.GetTask(ctx, "retired-no-session"); err != nil || task.AttentionReason != "delayed" || !task.NextCheckAt.Valid || task.NextCheckAt.Int64 != 900 {
		t.Fatalf("Task retired-no-session = %+v, %v; want untouched", task, err)
	}
	// legacy_scope_unknown stays untouched.
	if task, err := q.GetTask(ctx, "legacy"); err != nil || task.AttentionReason != "legacy_scope_unknown" || task.NextCheckAt.Valid {
		t.Fatalf("Task legacy = %+v, %v; want legacy_scope_unknown untouched", task, err)
	}
	// Existing in_review rows stay in_review.
	if task, err := q.GetTask(ctx, "in-review"); err != nil || task.Status != "in_review" {
		t.Fatalf("Task in-review = %+v, %v; want status in_review", task, err)
	}
	// Only unsent, unrendered task-progress outbox rows are superseded.
	for _, tc := range []struct {
		id     string
		status string
	}{{"ob-progress", "superseded"}, {"ob-rendered", "pending"}, {"ob-other", "pending"}} {
		var status string
		if err := conn.QueryRowContext(ctx, `SELECT status FROM outbox_messages WHERE id = ?`, tc.id).Scan(&status); err != nil || status != tc.status {
			t.Fatalf("outbox %s status = %q, %v; want %q", tc.id, status, err, tc.status)
		}
	}
	// reviewer_kind column is gone and foreign keys stay intact.
	var reviewerCols int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('tasks') WHERE name = 'reviewer_kind'`).Scan(&reviewerCols); err != nil || reviewerCols != 0 {
		t.Fatalf("reviewer_kind column count = %d, %v; want 0", reviewerCols, err)
	}
	assertIntactSchema(t, conn)
}
