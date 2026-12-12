package db_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
)

func TestUserMultipartNotificationFailureCleansOnlyItsAttachment(t *testing.T) {
	t.Parallel()
	conn := openMultipartOutbox(t)
	ctx := t.Context()
	q := sqlc.New(conn)
	noticeFileID := sql.NullString{String: "file:notification", Valid: true}
	independentFileID := sql.NullString{String: "file:independent", Valid: true}
	insertMultipartMessage(t, conn, "notification", "proactive", `{}`)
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
