// Package notify writes notification receipts in the caller's transaction.
package notify

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// Message describes the destinations and delivery policy that the caller selected.
type Message struct {
	ID, EventID, BotID, WebBotID         string
	SessionID                            int64
	SourceSubmissionID                   sql.NullString
	Kind, Peer, ChannelContext           string
	TopicKey, Body, Reason, Status       string
	Attachment                           *Attachment
	ShapeAttachment                      ShapeAttachment
	Now                                  time.Time
	DeliveredAt                          sql.NullInt64
	WriteWeb, AllowSupersede, Deferrable bool
}

// Attachment is one published Artifact Version. Body is the
// snapshot to queue if the destination selects native delivery.
type Attachment struct {
	Name, URL, MimeType, OperationKey string
	ArtifactID                        string
	ArtifactVersion                   int
	Body                              []byte
}

// ShapeAttachment selects the external notice text and whether it has a native
// file part. It uses metadata only and must work without a running channel.
type ShapeAttachment func(peer, text, url string, size int) (body string, nativeFile bool)

// Result identifies the row that the enqueue wrote or replayed.
type Result struct {
	ID                 string
	Inserted, Replayed bool
}

// EnqueueInTx writes to one or both destinations using only q. The caller owns
// the transaction and must roll it back on error.
func EnqueueInTx(ctx context.Context, q *sqlc.Queries, msg Message) (Result, error) {
	// A replay must never supersede the row that it would have inserted.
	id, err := q.FindNotificationReceipt(ctx, msg.EventID)
	if err == nil {
		return Result{ID: id, Replayed: true}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Result{}, err
	}

	var inserted bool
	if msg.Peer != "" {
		if msg.TopicKey != "" && msg.AllowSupersede {
			if err := q.SupersedeOutboxTopicFiles(ctx, sqlc.SupersedeOutboxTopicFilesParams{
				SessionID: msg.SessionID, Peer: msg.Peer, TopicKey: msg.TopicKey,
			}); err != nil {
				return Result{}, err
			}
			if _, err := q.SupersedeOutboxTopic(ctx, sqlc.SupersedeOutboxTopicParams{
				SessionID: msg.SessionID, Peer: msg.Peer, TopicKey: msg.TopicKey,
			}); err != nil {
				return Result{}, err
			}
		}
		var deliverAfter int64
		if msg.Deferrable {
			cfg, err := ReadQuietHours(ctx, q)
			if err != nil {
				return Result{}, err
			}
			deliverAfter, _ = NextQuietHoursEnd(msg.Now, cfg)
		}
		status := msg.Status
		if status == "" {
			status = "pending"
		}
		body := msg.Body
		var nativeFile bool
		if file := msg.Attachment; file != nil {
			if msg.ShapeAttachment == nil {
				return Result{}, errors.New("channel attachment policy is unavailable")
			}
			body, nativeFile = msg.ShapeAttachment(msg.Peer, body, file.URL, len(file.Body))
		}
		n, err := q.InsertOutboxMessage(ctx, sqlc.InsertOutboxMessageParams{
			ID: msg.ID, EventID: msg.EventID, BotID: msg.BotID, SessionID: msg.SessionID,
			SourceSubmissionID: msg.SourceSubmissionID, Kind: msg.Kind, Peer: msg.Peer,
			ChannelContext: msg.ChannelContext, TopicKey: msg.TopicKey, Body: body, Reason: msg.Reason,
			Status: status, CreatedAt: msg.Now.UnixMilli(), DeliveredAt: msg.DeliveredAt, DeliverAfter: deliverAfter,
		})
		if err != nil {
			return Result{}, err
		}
		inserted = n != 0
		if nativeFile {
			if err := enqueueFile(ctx, q, msg); err != nil {
				return Result{}, err
			}
		}
	}
	if msg.WriteWeb {
		body := msg.Body
		if file := msg.Attachment; file != nil {
			body = "[Download artifact](<" + file.URL + ">)\n\n" + body
		}
		webID := msg.ID
		if msg.Peer != "" {
			webID = "web:" + msg.ID
		}
		now := msg.Now.UnixMilli()
		n, err := q.InsertOutboxMessage(ctx, sqlc.InsertOutboxMessageParams{
			ID: webID, EventID: msg.EventID, BotID: cmp.Or(msg.WebBotID, msg.BotID), SessionID: msg.SessionID,
			SourceSubmissionID: msg.SourceSubmissionID, Kind: cmp.Or(msg.Kind, "proactive"), Peer: "web:timeline",
			Body: body, Status: "sent", CreatedAt: now, DeliveredAt: sql.NullInt64{Int64: now, Valid: true},
		})
		if err != nil {
			return Result{}, err
		}
		inserted = inserted || n != 0
	}
	if !inserted {
		return Result{}, nil
	}
	return Result{ID: msg.ID, Inserted: true}, nil
}

func enqueueFile(ctx context.Context, q *sqlc.Queries, msg Message) error {
	file := msg.Attachment
	n, err := q.CountOutboxFileSnapshots(ctx, msg.SourceSubmissionID)
	if err != nil {
		return err
	}
	if n >= 10 {
		return errors.New("10 files are already queued for this input")
	}
	// The file row copies the route and delivery time from the text row.
	if err := q.CreateNotificationFile(ctx, sqlc.CreateNotificationFileParams{NotificationID: msg.ID, Name: file.Name}); err != nil {
		return err
	}
	id := "file:" + msg.ID
	inserted, err := q.InsertNotificationFileSnapshot(ctx, sqlc.InsertNotificationFileSnapshotParams{
		ID: id, BotID: msg.BotID, SubmissionID: msg.SourceSubmissionID, OutboxID: sql.NullString{String: id, Valid: true},
		OperationKey: file.OperationKey, Name: file.Name, MimeType: cmp.Or(file.MimeType, http.DetectContentType(file.Body)), Body: file.Body,
		ArtifactID:      sql.NullString{String: file.ArtifactID, Valid: file.ArtifactID != ""},
		ArtifactVersion: sql.NullInt64{Int64: int64(file.ArtifactVersion), Valid: file.ArtifactID != ""},
	})
	if err != nil {
		return err
	}
	if inserted == 0 {
		return errors.New("native attachment route was denied")
	}
	return nil
}
