package delivery

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strconv"
	"time"

	"github.com/vaayne/dex/internal/channel"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/session"
)

const maxPartsPerFlush = 5
const multipartPrefix = `{"multipart":`

// Only multipart messages use an envelope. Next also advances for WeChat,
// where a successful send has no remote ID.
type frozenBatch struct {
	Parts      []channel.Part `json:"multipart"`
	Next       int64          `json:"next"`
	ProgressAt int64          `json:"progressAt"`
}

func partDeliveryID(id string, index int64) string {
	if index == 0 {
		return id
	}
	return id + ":" + strconv.FormatInt(index, 10)
}

func renderedMessage(parts []channel.Part) (string, error) {
	if len(parts) == 1 {
		encoded, err := json.Marshal(parts[0])
		return string(encoded), err
	}
	encoded, err := json.Marshal(frozenBatch{Parts: parts})
	return string(encoded), err
}

type partBatch struct {
	claimed    bool
	more       bool
	sendErr    error
	progressAt int64
}

func (m *Manager) sendBatch(ctx context.Context, name string, bot channel.Bot, r *sqlc.ListPendingOutboxMessagesRow, batch frozenBatch) (partBatch, error) {
	multipart := len(batch.Parts) > 1 || batch.Next > 0
	if batch.ProgressAt == 0 {
		batch.ProgressAt = r.CreatedAt
	}
	for i := 0; len(batch.Parts) > 0 && i < maxPartsPerFlush; i++ {
		part := batch.Parts[0]
		if i > 0 && m.partPace > 0 {
			timer, stop := m.timer(m.partPace)
			select {
			case <-ctx.Done():
			case <-timer:
			}
			stop()
		}
		if err := ctx.Err(); err != nil {
			return partBatch{}, err
		}
		var actor session.ChannelContext
		if err := json.Unmarshal([]byte(r.ChannelContext), &actor); err != nil {
			return partBatch{}, err
		}
		if m.pairingCheck != nil {
			if err := actor.CheckDelivery(ctx, m.q, m.channelID, r.Peer); err != nil {
				if errors.Is(err, db.ErrChannelTarget) || errors.Is(err, session.ErrChannelUnauthorized) {
					return partBatch{}, m.q.SupersedeOutboxByID(ctx, r.ID)
				}
				return partBatch{}, err
			}
		}
		active, err := m.q.CanSendOutbox(ctx, r.ID)
		if err != nil || !active {
			return partBatch{}, err
		}
		if err := ctx.Err(); err != nil {
			return partBatch{}, err
		}
		claimed, err := m.q.ClaimConversionSend(ctx, r.ID)
		if err != nil {
			return partBatch{}, err
		}
		part.SingleAttempt = claimed != 0
		receipt, sendErr := bot.Send(ctx, r.Peer, partDeliveryID(r.ID, batch.Next), part)
		if sendErr != nil || name != "wechat" && receipt.MessageID == "" {
			_, safe := errors.AsType[*channel.RetryError](sendErr)
			if part.SingleAttempt && !safe && !channel.DialFailed(sendErr) && !errors.Is(sendErr, channel.ErrPermanent) {
				// The platform may already have applied this part. Never repeat an unknown effect.
				settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				return partBatch{}, m.q.FailOutboxMessage(settle, sqlc.FailOutboxMessageParams{ID: r.ID, Reason: "Delivery outcome unknown"})
			}
			return partBatch{claimed: part.SingleAttempt, sendErr: unconfirmed(sendErr), progressAt: batch.ProgressAt}, nil
		}
		if !multipart {
			return partBatch{}, m.confirmDelivery(ctx, outboxMessage(*r), part, receipt)
		}
		batch.Next++
		batch.ProgressAt = m.now().UnixMilli()
		batch.Parts = batch.Parts[1:]
		advanced, err := m.confirmPartDelivery(ctx, r, batch, part, receipt)
		if err != nil || !advanced {
			return partBatch{}, err
		}
	}
	return partBatch{more: len(batch.Parts) > 0}, nil
}

func (m *Manager) confirmPartDelivery(ctx context.Context, r *sqlc.ListPendingOutboxMessagesRow, batch frozenBatch, part channel.Part, receipt channel.Receipt) (bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	finished := len(batch.Parts) == 0
	encoded, err := json.Marshal(batch)
	if err != nil {
		return false, err
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	q := m.q.WithTx(tx)
	rows, err := q.AdvanceOutboxMessage(ctx, sqlc.AdvanceOutboxMessageParams{
		ID: r.ID, Previous: r.RenderedMessage, Remaining: string(encoded),
		RemoteID: receipt.MessageID, RemoteKind: receipt.Kind,
		FinishedAt: sql.NullInt64{Valid: finished, Int64: batch.ProgressAt},
	})
	if err != nil {
		return false, err
	}
	advanced := rows == 1
	if !advanced {
		// Revocation can race an in-flight send. Retain its ID without resuming delivery.
		if receipt.MessageID == "" {
			return false, nil
		}
		rows, err = q.RecordLateOutboxReceipt(ctx, sqlc.RecordLateOutboxReceiptParams{ID: r.ID, RemoteID: receipt.MessageID, RemoteKind: receipt.Kind})
		if err != nil || rows == 0 {
			return false, err
		}
	}
	if r.SourceSubmissionID.Valid && (r.Kind == "reply" || r.Kind == "question") {
		if err := m.rememberQuestionMessage(ctx, q, r.SourceSubmissionID.String, r.Peer, receipt.MessageID); err != nil {
			return false, err
		}
	}
	if policy := m.policy(r.Peer); advanced && finished && policy != nil {
		if err := policy.Confirmed(ctx, q, outboxMessage(*r), part, receipt); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	r.RenderedMessage = string(encoded)
	r.Attempts = 0
	return advanced, nil
}
