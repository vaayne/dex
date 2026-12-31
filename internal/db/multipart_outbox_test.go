package db_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserMultipartNotificationFailureCleansOnlyItsAttachment(t *testing.T) {
	t.Parallel()
	conn := openMultipartOutbox(t)
	ctx := t.Context()
	q := sqlc.New(conn)
	noticeFileID := sql.NullString{String: "file:notification", Valid: true}
	independentFileID := sql.NullString{String: "file:independent", Valid: true}
	// Queue two independent notifications for the same bot, session and peer.
	for _, file := range []struct{ id, body string }{{"notification", "notice bytes"}, {"independent", "reply bytes"}} {
		insertMultipartMessage(t, conn, file.id)
		name := file.id + ".txt"
		if err := q.CreateNotificationFile(ctx, sqlc.CreateNotificationFileParams{NotificationID: file.id, Name: name}); err != nil {
			t.Fatal(err)
		}
		affected, err := q.InsertNotificationFileSnapshot(ctx, sqlc.InsertNotificationFileSnapshotParams{
			ID: "file:" + file.id, BotID: "fixture", OperationKey: file.id, Name: name, MimeType: "text/plain",
			OutboxID: sql.NullString{String: "file:" + file.id, Valid: true}, Body: []byte(file.body),
		})
		if err != nil || affected != 1 {
			t.Fatalf("insert notification snapshot affected %d rows (error %v), want one", affected, err)
		}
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
		INSERT INTO channels(id,platform,target_session_id) VALUES ('fixture','telegram',1);
INSERT INTO telegram_settings (channel_id, token, allowed_users) VALUES ('fixture', '123:fixture', '42');`)
}

func insertMultipartMessage(t *testing.T, conn *sql.DB, id string) {
	t.Helper()
	execMultipartSQL(t, conn, `INSERT INTO outbox_messages
		(id, event_id, bot_id,channel_id, session_id, kind, peer, channel_context, body, created_at, rendered_message)
		VALUES (?, ?, 'fixture','fixture', 1, 'proactive', 'telegram:42', '{"channelId":"fixture","targetId":1,"bindingVersion":1,"accountId":"123"}', 'body', 1, '{}')`, id, id)
}

func execMultipartSQL(t *testing.T, conn *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := conn.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}
