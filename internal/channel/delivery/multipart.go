package delivery

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/channel"
	"github.com/recally-io/dex/internal/db/sqlc"
)

const maxPartsPerFlush = 5
const multipartPrefix = `{"multipart":`

func multipartSentinel(n int) string { return multipartPrefix + strconv.Itoa(n) + "}" }

func parseMultipartSentinel(s string) (int, bool) {
	num, ok := strings.CutPrefix(s, multipartPrefix)
	if !ok || len(num) < 2 || num[len(num)-1] != '}' || num[0] < '1' || num[0] > '9' {
		return 0, false
	}
	n, err := strconv.Atoi(num[:len(num)-1])
	return n, err == nil && n >= 2
}

func partDeliveryID(id string, index int64) string {
	if index == 0 {
		return id
	}
	return id + ":" + strconv.FormatInt(index, 10)
}

func renderedMessage(parts []channel.Part) (string, error) {
	if len(parts) > 1 {
		return multipartSentinel(len(parts)), nil
	}
	encoded, err := json.Marshal(parts[0])
	return string(encoded), err
}

func (m *Manager) freezeParts(ctx context.Context, id string, parts []channel.Part) (bool, error) {
	payload, err := renderedMessage(parts)
	if err != nil {
		return false, err
	}
	params := sqlc.FreezeOutboxMessageParams{ID: id, RenderedMessage: payload}
	if len(parts) == 1 {
		rows, err := m.q.FreezeOutboxMessage(ctx, params)
		return rows == 1, err
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	q := m.q.WithTx(tx)
	rows, err := q.FreezeOutboxMessage(ctx, params)
	if rows != 1 || err != nil {
		return false, err
	}
	inserted, err := insertParts(ctx, q, id, parts)
	if err != nil {
		return false, err
	}
	if !inserted {
		return false, fmt.Errorf("multipart freeze: parent %q is not pending", id)
	}
	return true, tx.Commit()
}

// insertParts is called under the write transaction that froze or created the
// parent. If a pairing trigger failed a newly inserted parent, the first part
// inserts zero rows and none of the later parts are written.
func insertParts(ctx context.Context, q *sqlc.Queries, id string, parts []channel.Part) (bool, error) {
	for i, part := range parts {
		payload, err := json.Marshal(part)
		if err != nil {
			return false, err
		}
		rows, err := q.InsertOutboxPart(ctx, sqlc.InsertOutboxPartParams{OutboxID: id, PartIndex: int64(i), Payload: string(payload)})
		if err != nil {
			return false, err
		}
		if rows == 0 && i == 0 {
			return false, nil
		}
		if rows != 1 {
			return false, fmt.Errorf("multipart freeze: could not insert part %d for %q", i, id)
		}
	}
	return true, nil
}

type partBatch struct {
	more       bool
	sendErr    error
	progressAt int64
}

// sendBatch shares authorization and platform acknowledgement checks; only
// multipart delivery tracks per-part progress and preserves late receipts.
func (m *Manager) sendBatch(ctx context.Context, name string, bot channel.Bot, r *sqlc.ListPendingOutboxMessagesRow, count int, part channel.Part) (partBatch, error) {
	multipart := count > 1
	parts := []sqlc.ListPendingOutboxPartsRow{{}}
	if multipart {
		var err error
		parts, err = m.q.ListPendingOutboxParts(ctx, sqlc.ListPendingOutboxPartsParams{OutboxID: r.ID, Limit: maxPartsPerFlush + 1})
		if err != nil {
			return partBatch{}, err
		}
		if len(parts) == 0 {
			active, err := m.q.CanSendOutbox(ctx, r.ID)
			if err != nil || !active {
				return partBatch{}, err
			}
			return partBatch{}, fmt.Errorf("multipart delivery %q: pending row has no pending parts", r.ID)
		}
	}
	var progress sql.NullInt64
	for i, frozen := range parts[:min(maxPartsPerFlush, len(parts))] {
		if multipart {
			if frozen.PartIndex < 0 || frozen.PartIndex >= int64(count) {
				return partBatch{}, fmt.Errorf("multipart delivery %q: invalid part index %d", r.ID, frozen.PartIndex)
			}
			part = channel.Part{}
			if err := json.Unmarshal([]byte(frozen.Payload), &part); err != nil {
				return partBatch{}, err
			}
		}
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
		active, err := m.q.CanSendOutbox(ctx, r.ID)
		if err != nil || !active {
			return partBatch{}, err
		}
		if err := ctx.Err(); err != nil {
			return partBatch{}, err
		}
		id := r.ID
		if multipart {
			id = partDeliveryID(id, frozen.PartIndex)
		}
		receipt, sendErr := bot.Send(ctx, r.Peer, id, part)
		if sendErr != nil || name != "wechat" && receipt.MessageID == "" {
			if !progress.Valid && frozen.PartIndex > 0 {
				progress, err = m.q.GetOutboxPartDeliveredAt(ctx, sqlc.GetOutboxPartDeliveredAtParams{OutboxID: r.ID, PartIndex: frozen.PartIndex - 1})
				if err != nil {
					if errors.Is(err, sql.ErrNoRows) {
						// Revocation can remove all the parts during a failed request.
						if active, checkErr := m.q.CanSendOutbox(ctx, r.ID); checkErr == nil && !active {
							return partBatch{}, nil
						}
					}
					return partBatch{}, err
				}
			}
			progressAt := r.CreatedAt
			if progress.Valid {
				progressAt = progress.Int64
			}
			return partBatch{sendErr: unconfirmed(sendErr), progressAt: progressAt}, nil
		}
		if !multipart {
			return partBatch{}, m.confirmDelivery(ctx, outboxMessage(*r), part, receipt)
		}
		at := sql.NullInt64{Int64: m.now().UnixMilli(), Valid: true}
		confirmed, done, err := m.confirmPartDelivery(ctx, *r, frozen.PartIndex, part, receipt, at)
		if err != nil || done {
			return partBatch{}, err
		}
		if confirmed {
			r.Attempts, r.RetryAt, r.Error = 0, 0, ""
			progress = at
		}
	}
	return partBatch{more: len(parts) > maxPartsPerFlush}, nil
}

var errMultipartParentChanged = errors.New("multipart parent changed during confirmation")

// confirmed means this transaction advanced the retry state. done also covers
// revoked rows: they can retain a late receipt but must not send any more parts.
func (m *Manager) confirmPartDelivery(ctx context.Context, r sqlc.ListPendingOutboxMessagesRow, index int64, part channel.Part, receipt channel.Receipt, at sql.NullInt64) (confirmed, done bool, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	confirmed, done, err = m.confirmPartInTransaction(ctx, r, index, part, receipt, at)
	if errors.Is(err, errMultipartParentChanged) {
		// The first transaction rolled back. Re-enter once to use the same late
		// receipt path if the parent is no longer pending.
		return m.confirmPartInTransaction(ctx, r, index, part, receipt, at)
	}
	return confirmed, done, err
}

func (m *Manager) confirmPartInTransaction(ctx context.Context, r sqlc.ListPendingOutboxMessagesRow, index int64, part channel.Part, receipt channel.Receipt, at sql.NullInt64) (confirmed, done bool, err error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return false, false, err
	}
	defer func() { _ = tx.Rollback() }()
	q := m.q.WithTx(tx)
	rows, err := q.ConfirmOutboxPart(ctx, sqlc.ConfirmOutboxPartParams{OutboxID: r.ID, PartIndex: index, DeliveredAt: at, RemoteID: receipt.MessageID, RemoteKind: receipt.Kind})
	if err != nil {
		return false, false, err
	}
	if rows == 0 {
		parent, err := q.GetOutboxStatusAndRemotes(ctx, r.ID)
		if err != nil {
			return false, false, err
		}
		if parent.Status != "pending" {
			if err := m.retainLateReceipt(ctx, q, r, parent, receipt); err != nil {
				return false, false, err
			}
			return false, true, tx.Commit()
		}
		existing, err := q.GetOutboxPartDeliveredAt(ctx, sqlc.GetOutboxPartDeliveredAtParams{OutboxID: r.ID, PartIndex: index})
		if err != nil {
			return false, false, err
		}
		if !existing.Valid {
			return false, false, fmt.Errorf("multipart delivery %q: part %d was not confirmed", r.ID, index)
		}
		return false, false, tx.Commit()
	}
	if err := m.rememberPartQuestion(ctx, q, r, receipt); err != nil {
		return false, false, err
	}
	more, err := q.HasPendingOutboxParts(ctx, r.ID)
	if err != nil {
		return false, false, err
	}
	if more {
		if r.Attempts > 0 || r.RetryAt > 0 || r.Error != "" {
			if err := q.ResetOutboxRetry(ctx, r.ID); err != nil {
				return false, false, err
			}
		}
		return true, false, tx.Commit()
	}
	stored, err := q.ListOutboxPartReceipts(ctx, r.ID)
	if err != nil {
		return false, false, err
	}
	remotes := make([]channel.RemoteMessage, 0, len(stored))
	for _, remote := range stored {
		remotes = append(remotes, channel.RemoteMessage{ID: remote.RemoteID, Kind: remote.RemoteKind})
	}
	encoded, err := json.Marshal(remotes)
	if err != nil {
		return false, false, err
	}
	rows, err = q.MarkMultipartOutboxSent(ctx, sqlc.MarkMultipartOutboxSentParams{ID: r.ID, DeliveredAt: at, RemoteIds: string(encoded)})
	if err != nil {
		return false, false, err
	}
	if rows != 1 {
		return false, false, fmt.Errorf("%w: %q", errMultipartParentChanged, r.ID)
	}
	if policy := m.policy(r.Peer); policy != nil {
		if err := policy.Confirmed(ctx, q, outboxMessage(r), part, receipt); err != nil {
			return false, false, err
		}
	}
	return true, true, tx.Commit()
}

func (m *Manager) retainLateReceipt(ctx context.Context, q *sqlc.Queries, r sqlc.ListPendingOutboxMessagesRow, parent sqlc.GetOutboxStatusAndRemotesRow, receipt channel.Receipt) error {
	if receipt.MessageID == "" {
		return nil
	}
	var remotes []channel.RemoteMessage
	if err := json.Unmarshal([]byte(parent.RemoteIds), &remotes); err != nil {
		return err
	}
	remote := channel.RemoteMessage{ID: receipt.MessageID, Kind: receipt.Kind}
	if !slices.Contains(remotes, remote) {
		encoded, err := json.Marshal(append(remotes, remote))
		if err != nil {
			return err
		}
		rows, err := q.UpdateOutboxRemoteIDs(ctx, sqlc.UpdateOutboxRemoteIDsParams{ID: r.ID, Status: parent.Status, RemoteIds: string(encoded)})
		if err != nil {
			return err
		}
		if rows != 1 {
			return fmt.Errorf("multipart delivery %q: could not retain late receipt", r.ID)
		}
	}
	return m.rememberPartQuestion(ctx, q, r, receipt)
}

func (m *Manager) rememberPartQuestion(ctx context.Context, q *sqlc.Queries, r sqlc.ListPendingOutboxMessagesRow, receipt channel.Receipt) error {
	if r.SourceSubmissionID.Valid && (r.Kind == "reply" || r.Kind == "question") {
		return m.rememberQuestionMessage(ctx, q, r.SourceSubmissionID.String, r.Peer, receipt.MessageID)
	}
	return nil
}
