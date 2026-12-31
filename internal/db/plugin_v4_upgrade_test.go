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

func TestUserKeepsEventHistoryWhenPluginPermissionsAreReset(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "control.sqlite")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	const before = 20261223120000
	// Given an installed plugin with an authorized Bot, credentials and held history.
	if _, err := provider.UpTo(ctx, before); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot', 'Bot', '', '', 1);
		INSERT INTO plugins (name, package, digest, manifest, enabled) VALUES ('feed', x'00', 'digest', '{}', 1);
		INSERT INTO plugin_sources (id, plugin_name, name, enabled, config, hold_unmatched) VALUES ('old', 'feed', 'Feed', 1, '{}', 1);
		INSERT INTO bot_plugins VALUES ('bot', 'feed');
		INSERT INTO vault_entries VALUES ('credential', '', 'plugin-source/old', x'00', 1), ('credential', '', 'mail', x'00', 1);
		INSERT INTO events (id, namespace, change_key, event_type, objects, revision, content, source_url, occurred_at, received_at, disposition, trusted_bot_id)
		VALUES ('history', 'feed/old', 'change', 'review', '[]', '1', 'Keep me', '', 1, 2, 'unmatched', 'bot');
		INSERT INTO event_holds (event_id, held_at) VALUES ('history', 2);
		INSERT INTO event_receipts VALUES ('feed/old', 'delivery', 'history');
		INSERT INTO sessions (id, bot_id, channel_key, created_at) VALUES (1, 'bot', 'main', 1);
		INSERT INTO submissions (id, session_id, content, status, source, created_at) VALUES
			('root', 1, '{}', 'done', 'user', 1),
			('tool-answer', 1, '{}', 'pending', 'user', 1),
			('delete-answer', 1, '{}', 'pending', 'user', 1),
			('monitor:monitor-fired:1', 1, '{}', 'pending', 'wake', 1),
			('mixed-wake', 1, '{"items":[{"reason":"monitor_ended","causeId":"monitor:monitor-fired:1"},{"reason":"timeline_entry","causeId":"3"}]}', 'pending', 'task', 1);
		INSERT INTO questions (id, bot_id, session_id, source_submission_id, tool_operation_key, text, options_json, status, action, answer_submission_id, approval, created_at) VALUES
			('tool', 'bot', 1, 'root', 'tool-op', 'Allow?', '[]', 'answered', 'tool', 'tool-answer', '{"tool":"bash"}', 1),
			('delete', 'bot', 1, 'root', 'delete-op', 'Delete?', '[]', 'answered', 'bot_delete', 'delete-answer', '{"fingerprint":"safe"}', 1);
		INSERT INTO monitors (id, operation_key, bot_id, session_id, root_request_id, source_submission_id, chain_depth, due_at, prompt, state, fire_submission_id, created_at, updated_at, kind) VALUES
			('monitor-fired', 'fired-op', 'bot', 1, 'root', 'root', 0, 1, '', 'fired', 'monitor:monitor-fired:1', 1, 1, 'event'),
			('monitor-open', 'open-op', 'bot', 1, 'root', 'root', 0, 1, '', 'scheduled', NULL, 1, 1, 'event'),
			('timer-open', 'timer-op', 'bot', 1, 'root', 'root', 0, 1, '', 'scheduled', NULL, 1, 1, 'timer');
	`); err != nil {
		t.Fatal(err)
	}

	// When Dex upgrades, the owner must reinstall and grant tools individually.
	if _, err := provider.UpTo(ctx, 20261224140000); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT name FROM plugins`)
	assertTaskBoardRows(t, conn, `SELECT name FROM sqlite_schema WHERE name IN ('bot_plugins', 'plugin_sources')`)
	assertTaskBoardRows(t, conn, `SELECT name FROM vault_entries`, "mail")
	assertTaskBoardRows(t, conn, `SELECT e.content FROM events e JOIN event_holds h ON h.event_id = e.id
		JOIN event_receipts r ON r.event_id = e.id WHERE e.trusted_bot_id IS NULL`, "Keep me")

	assertTaskBoardRows(t, conn, `SELECT id || ':' || status FROM submissions ORDER BY id`,
		"delete-answer:pending", "mixed-wake:pending", "monitor:monitor-fired:1:unanswered", "root:done", "tool-answer:unanswered")
	assertTaskBoardRows(t, conn, `SELECT content ->> '$.items[0].reason' FROM submissions
		WHERE id = 'mixed-wake' AND json_array_length(content, '$.items') = 1`, "timeline_entry")
	assertTaskBoardRows(t, conn, `SELECT id || ':' || status || ':' || coalesce(approval, '') FROM questions ORDER BY id`,
		`delete:answered:{"fingerprint":"safe"}`, "tool:dismissed:")
	assertTaskBoardRows(t, conn, `SELECT id || ':' || state FROM monitors ORDER BY id`,
		"monitor-fired:fired", "monitor-open:cancelled", "timer-open:scheduled")

	// Then a tool-only package works with zero subscriptions.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO plugins (name, enabled) VALUES ('feed', 1);
		INSERT INTO bot_plugin_tools (bot_id, plugin_name, tool_name) VALUES ('bot', 'feed', 'read');
	`); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT b.tool_name FROM bot_plugin_tools b JOIN plugins p ON p.name = b.plugin_name
		WHERE p.enabled = 1 AND NOT EXISTS (SELECT 1 FROM event_subscriptions)`, "read")
	assertIntactSchema(t, conn)

	// A schema rollback preserves history. The old permissions require a backup.
	if _, err := provider.DownTo(ctx, before); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT name FROM plugins`)
	assertTaskBoardRows(t, conn, `SELECT content FROM events`, "Keep me")
	assertIntactSchema(t, conn)
}

func TestUserKeepsFrozenEventsWhenLaterEventsArrive(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)

	// Given an active source and its first Event.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot', 'Bot', '', '', 1);
		INSERT INTO plugins (name, enabled) VALUES ('feed', 1);
	`); err != nil {
		t.Fatal(err)
	}
	source, err := q.CreateEventSubscription(ctx, sqlc.CreateEventSubscriptionParams{
		ID: "source", PluginName: "feed", BotID: "bot", Name: "Feed", Enabled: 1, Config: "{}", Mode: "realtime",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.UpdateEventSubscription(ctx, sqlc.UpdateEventSubscriptionParams{
		ID: source.ID, BotID: "other", Name: "Other", Config: "{}", Mode: "realtime",
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("update under a different Bot: %v", err)
	}
	session, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: "bot", ChannelKey: "event:" + source.ID, CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	save := func(id string, occurredAt int64) sqlc.Event {
		t.Helper()
		row, err := q.StoreEvent(ctx, sqlc.StoreEventParams{
			ID: id, SubscriptionID: sql.NullString{String: source.ID, Valid: true}, Namespace: "source:" + source.ID,
			ChangeKey: sql.NullString{String: id, Valid: true}, EventType: "review", Objects: "[]",
			OccurredAt: occurredAt, ReceivedAt: 2, Title: id, Summary: "Review update",
		})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	first := save("first", 2)

	// When the batch and submission commit, a later Event with an older source timestamp still follows it.
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	w := q.WithTx(tx)
	if _, err := w.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "sort", SessionID: session.ID, Content: "{}", Attachments: "null", Source: db.SourceEvent, CreatedAt: 3,
	}); err != nil {
		t.Fatal(err)
	}
	batch := sqlc.InsertSortingBatchParams{
		ID: "batch", SubscriptionID: source.ID, EventIds: `["first"]`, LastEventSeq: first.ReceivedSeq.Int64,
		SubmissionID: sql.NullString{String: "sort", Valid: true}, CreatedAt: 3,
	}
	if err := w.InsertSortingBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	later := save("later", 1)

	// Then another scheduler pass sees the same frozen batch and cannot open a second one.
	if later.ReceivedSeq.Int64 <= first.ReceivedSeq.Int64 {
		t.Fatalf("receipt order: first %v, later %v", first.ReceivedSeq, later.ReceivedSeq)
	}
	open, err := q.GetOpenEventSubscriptionBatch(ctx, source.ID)
	if err != nil || open.EventIds != batch.EventIds || open.SubmissionID != batch.SubmissionID {
		t.Fatalf("frozen batch: %+v, %v", open, err)
	}
	batch.ID = "competing"
	batch.SubmissionID = sql.NullString{}
	if err := q.InsertSortingBatch(ctx, batch); err == nil {
		t.Fatal("opened a second batch for the same source")
	}
	if cleared, err := q.ClearExpiredEventBodies(ctx, 10); err != nil || cleared != 0 {
		t.Fatalf("cleared %d events while sorting remained pending: %v", cleared, err)
	}
	if _, err := q.DeleteEventSubscription(ctx, source.ID); err != nil {
		t.Fatal(err)
	}
	eventSession, err := q.GetEventSubscriptionEventSession(ctx, source.ID)
	if err != nil || eventSession.ID != session.ID {
		t.Fatalf("read-only session: %+v, %v", eventSession, err)
	}
	history, err := q.ListEventSubscriptionEventHistory(ctx, sqlc.ListEventSubscriptionEventHistoryParams{
		SubscriptionID: sql.NullString{String: source.ID, Valid: true}, MaxRows: 10,
	})
	if err != nil || len(history) != 2 || history[0].ID != later.ID || history[1].ID != first.ID {
		t.Fatalf("event history: %+v, %v", history, err)
	}
	if cleared, err := q.ClearExpiredEventBodies(ctx, 10); err != nil || cleared != 1 {
		t.Fatalf("cleared %d events after source deletion, want 1: %v", cleared, err)
	}
	assertTaskBoardRows(t, conn, `SELECT id || ':' || title FROM events ORDER BY received_seq`, "first:first", "later:")
	assertTaskBoardRows(t, conn, `SELECT event_ids FROM event_batches`, `["first"]`)
}
