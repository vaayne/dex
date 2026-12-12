package db_test

import (
	"database/sql"
	_ "embed"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
)

//go:embed queries/outbox.sql
var multipartOutboxQueries string

func TestUserMultipartOutboxMigrationPreservesReceiptsAndSingleMessages(t *testing.T) {
	t.Parallel()
	const version = 20261212074537
	ctx := t.Context()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "control.sqlite")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(name string) bool {
		return name <= "20261212074537_multipart_outbox.sql"
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}

	// Given historical frozen single-message rows, including an already sent receipt.
	seedMultipartOutbox(t, conn)
	execMultipartSQL(t, conn, `INSERT INTO feishu_settings (bot_id, app_id, app_secret, brand, owner_id)
		VALUES ('fixture', 'app', 'fixture', 'feishu', 'owner');`)
	execMultipartSQL(t, conn, `INSERT INTO wechat_settings (bot_id, token, base_url, wechat_bot_id, owner)
		VALUES ('fixture', 'fixture', 'https://example.invalid', 'wxbot', 'owner');`)
	execMultipartSQL(t, conn, `INSERT INTO outbox_messages
		(id, event_id, bot_id, session_id, kind, peer, channel_context, body, created_at, rendered_message, status, remote_ids, delivered_at)
		VALUES
		('tg', 'tg', 'fixture', 1, 'proactive', 'telegram:42', '{"accountId":"123"}', 'body', 1, '{"rich":{"version":1,"html":"<p>one</p>"}}', 'pending', '[]', NULL),
		('card', 'card', 'fixture', 1, 'proactive', 'feishu:owner', '{"accountId":"app"}', 'body', 2, '{"text":"one","card":"{\"schema\":\"2.0\"}"}', 'pending', '[]', NULL),
		('text', 'text', 'fixture', 1, 'proactive', 'feishu:owner', '{"accountId":"app"}', 'body', 3, '{"text":"one"}', 'pending', '[]', NULL),
		('wx', 'wx', 'fixture', 1, 'proactive', 'wechat:owner', '{"accountId":"wxbot"}', 'body', 4, '{"text":"one"}', 'pending', '[]', NULL),
		('sent', 'sent', 'fixture', 1, 'proactive', 'telegram:42', '{"accountId":"123"}', 'body', 5, '{"text":"already sent"}', 'sent', '[{"id":"existing","kind":"message"}]', 6);`)
	q := sqlc.New(conn)
	singles := map[string]sqlc.OutboxMessage{}
	for _, id := range []string{"tg", "card", "text", "wx", "sent"} {
		row, err := q.GetOutboxMessage(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if id != "sent" && row.Status != "pending" {
			t.Fatalf("single-message fixture %s: status = %q, want pending", id, row.Status)
		}
		singles[id] = row
	}
	assertSinglesUnchanged := func(phase string) {
		t.Helper()
		for id, want := range singles {
			if got, err := q.GetOutboxMessage(ctx, id); err != nil || got != want {
				t.Errorf("%s changed frozen row %s: got %+v, want %+v (error %v)", phase, id, got, want, err)
			}
		}
	}

	// When upgrading, the single messages stay untouched and gain no part rows.
	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	assertSinglesUnchanged("upgrade")
	var count int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_parts`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("parts after upgrade = %d, want zero (error %v)", count, err)
	}

	// When downgrading with a message partially delivered, only the active multipart row fails.
	insertMultipartMessage(t, conn, "active", "proactive", `{"multipart":4}`)
	execMultipartSQL(t, conn, `UPDATE outbox_messages SET retry_at = 99 WHERE id = 'active';
		INSERT INTO outbox_parts (outbox_id, part_index, payload, delivered_at, remote_id, remote_kind) VALUES
		('active', 1, '{}', 12, 'second', 'message'),
		('active', 0, '{}', 11, 'first', 'message'),
		('active', 2, '{}', 13, '', ''),
		('active', 3, '{}', NULL, '', '');`)
	if _, err := p.Down(ctx); err != nil {
		t.Fatal(err)
	}
	assertSinglesUnchanged("downgrade")
	row, err := q.GetOutboxMessage(ctx, "active")
	const receipts = `[{"id":"first","kind":"message"},{"id":"second","kind":"message"}]`
	if err != nil || row.Status != "failed" || row.RetryAt != 0 || row.DeliveredAt.Valid ||
		row.Error != "multipart delivery downgraded" || row.RemoteIds != receipts {
		t.Fatalf("downgrade did not retain confirmed receipts on the failed multipart row: %+v (error %v)", row, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE name = 'outbox_parts'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("outbox_parts schema entries after downgrade = %d, want zero (error %v)", count, err)
	}
}

func TestUserMultipartOutboxReadsOnlyPendingPartsAndPointLooksUpProgress(t *testing.T) {
	t.Parallel()
	conn := openMultipartOutbox(t)
	ctx := t.Context()
	insertMultipartMessage(t, conn, "active", "proactive", `{"multipart":64}`)
	// Given a long confirmed prefix and one remaining payload.
	execMultipartSQL(t, conn, `WITH RECURSIVE indices(i) AS (VALUES(0) UNION ALL SELECT i+1 FROM indices WHERE i < 63)
		INSERT INTO outbox_parts (outbox_id, part_index, payload, delivered_at)
		SELECT 'active', i, 'part', CASE WHEN i < 63 THEN 100 + i END FROM indices;`)

	// Check runtime results through sqlc and the access paths of its source SQL in SQLite.
	q := sqlc.New(conn)
	partArgs := sqlc.ListPendingOutboxPartsParams{OutboxID: "active", Limit: 5}
	parts, err := q.ListPendingOutboxParts(ctx, partArgs)
	if err != nil || len(parts) != 1 || parts[0].PartIndex != 63 || parts[0].Payload != "part" {
		t.Fatalf("pending parts = %+v (error %v), want only part 63", parts, err)
	}
	const pendingPlan = "SEARCH outbox_parts USING INDEX outbox_parts_pending (outbox_id=?)"
	outboxID := sql.Named("outbox_id", partArgs.OutboxID)
	requireMultipartPlan(t, conn, "ListPendingOutboxParts", pendingPlan, outboxID, sql.Named("limit", partArgs.Limit))

	pending, err := q.HasPendingOutboxParts(ctx, "active")
	if err != nil || !pending {
		t.Fatalf("pending parts exist = %v (error %v), want true", pending, err)
	}
	requireMultipartPlan(t, conn, "HasPendingOutboxParts", pendingPlan, outboxID)

	progress := sqlc.GetOutboxPartDeliveredAtParams{OutboxID: partArgs.OutboxID, PartIndex: 62}
	at, err := q.GetOutboxPartDeliveredAt(ctx, progress)
	if err != nil || !at.Valid || at.Int64 != 162 {
		t.Fatalf("part 62 delivered_at = %+v (error %v), want 162", at, err)
	}
	requireMultipartPlan(t, conn, "GetOutboxPartDeliveredAt",
		"SEARCH outbox_parts USING INDEX sqlite_autoindex_outbox_parts_1 (outbox_id=? AND part_index=?)",
		outboxID, sql.Named("part_index", progress.PartIndex))

	messageArgs := sqlc.ListPendingOutboxMessagesParams{
		BotID: "fixture", Channel: sql.NullString{String: "telegram", Valid: true}, Now: 1,
	}
	messages, err := q.ListPendingOutboxMessages(ctx, messageArgs)
	if err != nil || len(messages) != 1 || messages[0].ID != "active" {
		t.Fatalf("pending messages = %+v (error %v), want only active", messages, err)
	}
	rows, err := conn.QueryContext(ctx, multipartOutboxQuery(t, "ListPendingOutboxMessages"),
		sql.Named("bot_id", messageArgs.BotID), sql.Named("channel", messageArgs.Channel), sql.Named("now", messageArgs.Now))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(columns, "body") || slices.Contains(columns, "remote_ids") {
		t.Errorf("ListPendingOutboxMessages projects bulk data: %v", columns)
	}
	count := 0
	for rows.Next() {
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("ListPendingOutboxMessages projection query returned %d rows, want one", count)
	}
}

func TestUserMultipartOutboxCannotMarkFailedParentSent(t *testing.T) {
	t.Parallel()
	conn := openMultipartOutbox(t)
	ctx := t.Context()
	q := sqlc.New(conn)
	insertMultipartMessage(t, conn, "revoked", "proactive", `{"multipart":2}`)
	execMultipartSQL(t, conn, `INSERT INTO outbox_parts (outbox_id, part_index, payload, delivered_at, remote_id, remote_kind) VALUES
		('revoked', 0, '{}', 10, 'already-confirmed', 'message'), ('revoked', 1, '{}', NULL, '', '');`)
	if err := q.FailOutboxMessage(ctx, sqlc.FailOutboxMessageParams{ID: "revoked", Reason: "revoked"}); err != nil {
		t.Fatal(err)
	}

	// A delayed completion must not resurrect the failed message or overwrite its receipt.
	affected, err := q.MarkMultipartOutboxSent(ctx, sqlc.MarkMultipartOutboxSentParams{
		ID: "revoked", DeliveredAt: sql.NullInt64{Int64: 20, Valid: true}, RemoteIds: `[{"id":"stale"}]`,
	})
	if err != nil || affected != 0 {
		t.Fatalf("MarkMultipartOutboxSent affected %d rows (error %v), want zero", affected, err)
	}
	row, err := q.GetOutboxMessage(ctx, "revoked")
	if err != nil || row.Status != "failed" || row.Error != "revoked" || row.DeliveredAt.Valid ||
		row.RemoteIds != `[{"id":"already-confirmed","kind":"message"}]` {
		t.Fatalf("failed multipart parent lost its failure or receipt: %+v (error %v)", row, err)
	}
}

func TestUserMultipartNotificationFailureCleansOnlyItsAttachment(t *testing.T) {
	t.Parallel()
	conn := openMultipartOutbox(t)
	ctx := t.Context()
	q := sqlc.New(conn)
	noticeFileID := sql.NullString{String: "file:notification", Valid: true}
	independentFileID := sql.NullString{String: "file:independent", Valid: true}
	insertMultipartMessage(t, conn, "notification", "proactive", `{"multipart":2}`)
	execMultipartSQL(t, conn, `INSERT INTO outbox_parts (outbox_id, part_index, payload, delivered_at, remote_id, remote_kind) VALUES
		('notification', 0, '{}', 10, 'first', 'message'), ('notification', 1, '{}', NULL, '', '');`)
	if err := q.CreateNotificationFile(ctx, sqlc.CreateNotificationFileParams{NotificationID: "notification", Name: "notice.txt"}); err != nil {
		t.Fatal(err)
	}
	affected, err := q.InsertNotificationFileSnapshot(ctx, sqlc.InsertNotificationFileSnapshotParams{
		ID: "notice-snapshot", BotID: "fixture", OperationKey: "notice-op", Name: "notice.txt", MimeType: "text/plain",
		OutboxID: noticeFileID, Body: []byte("notice bytes"),
	})
	if err != nil || affected != 1 {
		t.Fatalf("insert notification snapshot affected %d rows (error %v), want one", affected, err)
	}

	// Queue a separate file delivery for the same bot, session and peer through the regular queries.
	insertMultipartMessage(t, conn, "reply", "reply", "")
	execMultipartSQL(t, conn, `INSERT INTO submissions (id, session_id, content, status, created_at) VALUES ('input', 1, '', 'pending', 1);
		UPDATE outbox_messages SET source_submission_id = 'input' WHERE id = 'reply';
		INSERT INTO outbox_files (id, bot_id, operation_key, submission_id, name, mime_type, body)
		VALUES ('independent', 'fixture', 'reply-op', 'input', 'reply.txt', 'text/plain', CAST('reply bytes' AS BLOB));`)
	source := sql.NullString{String: "input", Valid: true}
	if err := q.CreateFileDeliveries(ctx, sqlc.CreateFileDeliveriesParams{OutboxID: "reply", SubmissionID: source}); err != nil {
		t.Fatal(err)
	}
	if err := q.BindFileDeliveries(ctx, source); err != nil {
		t.Fatal(err)
	}
	if err := q.SetOutboxError(ctx, sqlc.SetOutboxErrorParams{ID: "notification", RetryAt: 100, Reason: "temporary failure"}); err != nil {
		t.Fatal(err)
	}
	if snapshot, err := q.GetOutboxFile(ctx, noticeFileID); err != nil || string(snapshot.Body) != "notice bytes" {
		t.Fatalf("snapshot must remain during retry: %+v (error %v)", snapshot, err)
	}
	if err := q.SetOutboxError(ctx, sqlc.SetOutboxErrorParams{ID: "file:notification", RetryAt: 101, Reason: "delayed file"}); err != nil {
		t.Fatal(err)
	}

	// Permanently failing notification text cancels just its attachment and releases that snapshot.
	const reason = "permanent text failure"
	if err := q.FailOutboxMessage(ctx, sqlc.FailOutboxMessageParams{ID: "notification", Reason: reason}); err != nil {
		t.Fatal(err)
	}
	file, err := q.GetOutboxMessage(ctx, "file:notification")
	if err != nil || file.Status != "failed" || file.Error != reason || file.RetryAt != 0 {
		t.Fatalf("notification attachment was not canceled: %+v (error %v)", file, err)
	}
	if _, err := q.GetOutboxFile(ctx, noticeFileID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("notification attachment snapshot was not released: %v", err)
	}
	independent, err := q.GetOutboxMessage(ctx, "file:independent")
	if err != nil || independent.Status != "pending" {
		t.Fatalf("independent attachment should stay pending: %+v (error %v)", independent, err)
	}
	if snapshot, err := q.GetOutboxFile(ctx, independentFileID); err != nil || string(snapshot.Body) != "reply bytes" {
		t.Fatalf("independent attachment snapshot was not retained: %+v (error %v)", snapshot, err)
	}
}

func openMultipartOutbox(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	seedMultipartOutbox(t, conn)
	return conn
}

func seedMultipartOutbox(t *testing.T, conn *sql.DB) {
	t.Helper()
	execMultipartSQL(t, conn, `INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('fixture', 'Fixture', '', '', 1);
		INSERT INTO sessions (id, bot_id, channel_key, created_at) VALUES (1, 'fixture', 'main', 1);
		INSERT INTO telegram_settings (bot_id, token, allowed_users) VALUES ('fixture', '123:fixture', '42');`)
}

func insertMultipartMessage(t *testing.T, conn *sql.DB, id, kind, rendered string) {
	t.Helper()
	execMultipartSQL(t, conn, `INSERT INTO outbox_messages
		(id, event_id, bot_id, session_id, kind, peer, channel_context, body, created_at, rendered_message)
		VALUES (?, ?, 'fixture', 1, ?, 'telegram:42', '{"accountId":"123"}', 'body', 1, ?)`, id, id, kind, rendered)
}

func execMultipartSQL(t *testing.T, conn *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := conn.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func multipartOutboxQuery(t *testing.T, name string) string {
	t.Helper()
	_, section, ok := strings.Cut(multipartOutboxQueries, "-- name: "+name+" ")
	if !ok {
		t.Fatalf("outbox query %s not found", name)
	}
	_, statement, _ := strings.Cut(section, "\n")
	statement, _, _ = strings.Cut(statement, "\n-- name: ")
	return strings.TrimSpace(statement)
}

func requireMultipartPlan(t *testing.T, conn *sql.DB, name, want string, args ...any) {
	t.Helper()
	rows, err := conn.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+multipartOutboxQuery(t, name), args...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var details []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	plan := strings.Join(details, "\n")
	if !strings.Contains(plan, want) || strings.Contains(plan, "TEMP B-TREE") || strings.Contains(plan, "SCAN outbox_parts") {
		t.Errorf("%s plan = %s; want %q without a part-table scan or sort", name, plan, want)
	}
}
