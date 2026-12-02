// Package notify writes notification receipts in the caller's transaction.
package notify

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
)

// Message describes the destinations and delivery policy that the caller selected.
type Message struct {
	ID, EventID, BotID                      string
	SessionID                               int64
	SourceSubmissionID                      sql.NullString
	Kind, Peer, ChannelContext              string
	TopicKey, Body, WebBody, Reason, Status string
	Now                                     time.Time
	DeliveredAt                             sql.NullInt64
	WriteWeb, AllowSupersede, Deferrable    bool
}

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
		n, err := q.InsertOutboxMessage(ctx, sqlc.InsertOutboxMessageParams{
			ID: msg.ID, EventID: msg.EventID, BotID: msg.BotID, SessionID: msg.SessionID,
			SourceSubmissionID: msg.SourceSubmissionID, Kind: msg.Kind, Peer: msg.Peer,
			ChannelContext: msg.ChannelContext, TopicKey: msg.TopicKey, Body: msg.Body, Reason: msg.Reason,
			Status: status, CreatedAt: msg.Now.UnixMilli(), DeliveredAt: msg.DeliveredAt, DeliverAfter: deliverAfter,
		})
		if err != nil {
			return Result{}, err
		}
		inserted = n != 0
	}
	if msg.WriteWeb {
		if err := q.InsertWebNotification(ctx, sqlc.InsertWebNotificationParams{
			ID: msg.ID, EventID: msg.EventID, BotID: msg.BotID, SessionID: msg.SessionID,
			SourceSubmissionID: msg.SourceSubmissionID.String, Body: cmp.Or(msg.WebBody, msg.Body), CreatedAt: msg.Now.UnixMilli(),
		}); err != nil {
			return Result{}, err
		}
		inserted = true
	}
	if !inserted {
		return Result{}, nil
	}
	return Result{ID: msg.ID, Inserted: true}, nil
}
