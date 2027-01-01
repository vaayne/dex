package delivery

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/channel"
	"github.com/vaayne/dex/internal/channel/markdown"
	"github.com/vaayne/dex/internal/db/sqlc"
)

const (
	minOutboxAttemptsBeforeExpiry = 20
	maxOutboxRetryAge             = 24 * time.Hour
)

func (m *Manager) flush(ctx context.Context, name string, rt *runtime) (time.Duration, error) {
	commands, err := m.q.ListChannelCommands(ctx, m.channelID)
	if err != nil {
		return 0, err
	}
	for _, c := range commands {
		if strings.HasPrefix(c.Peer, name+":") {
			if err := m.CompleteCommand(ctx, c.SourceKey); err != nil {
				return 0, err
			}
		}
	}
	acks, err := m.q.ListChannelCommandReplies(ctx, sqlc.ListChannelCommandRepliesParams{ChannelID: m.channelID, Prefix: sql.NullString{String: name + ":", Valid: true}})
	if err != nil {
		return 0, err
	}
	for _, r := range acks {
		if err := m.queueCommandReply(ctx, rt.bot, r); err != nil {
			return 0, err
		}
	}
	replies, err := m.q.ListPendingOutboxMessages(ctx, sqlc.ListPendingOutboxMessagesParams{
		ChannelID: m.channelID, Channel: sql.NullString{String: name, Valid: true}, Now: m.now().UnixMilli(),
	})
	if err != nil {
		return 0, err
	}
	if rt.peerNextAt == nil {
		rt.peerNextAt = make(map[string]time.Time)
	}
	for peer, next := range rt.peerNextAt {
		if !next.After(m.now()) {
			delete(rt.peerNextAt, peer)
		}
	}
	blocked := make(map[string]bool)
	var nextWake time.Duration
	schedule := func(wait time.Duration) {
		if wait > 0 && (nextWake == 0 || wait < nextWake) {
			nextWake = wait
		}
	}
	for _, r := range replies {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if blocked[r.Peer] {
			continue
		}
		multipart := strings.HasPrefix(r.RenderedMessage, multipartPrefix)
		control := r.Kind == "control" || r.Kind == "feedback"
		if wait := rt.peerNextAt[r.Peer].Sub(m.now()); wait > 0 && (!control || multipart) {
			blocked[r.Peer] = true
			schedule(wait)
			continue
		}
		if wait := time.UnixMilli(r.RetryAt).Sub(m.now()); wait > 0 {
			blocked[r.Peer] = true
			schedule(wait)
			continue
		}
		var frozen frozenBatch
		var sendErr error
		switch {
		case multipart:
			sendErr = json.Unmarshal([]byte(r.RenderedMessage), &frozen)
			if sendErr == nil && (len(frozen.Parts) == 0 || frozen.Next < 0) {
				sendErr = fmt.Errorf("%w: invalid saved message", channel.ErrPermanent)
			}
		case r.Kind == "file" || r.RenderedMessage != "":
			var part channel.Part
			part, sendErr = m.renderFrozen(ctx, r)
			frozen.Parts = []channel.Part{part}
		default:
			frozen.Parts, sendErr = m.renderNew(ctx, rt.bot, r)
			if sendErr == nil {
				payload, err := renderedMessage(frozen.Parts)
				if err != nil {
					return 0, err
				}
				rows, err := m.q.FreezeOutboxMessage(ctx, sqlc.FreezeOutboxMessageParams{ID: r.ID, RenderedMessage: payload})
				if err != nil {
					return 0, err
				}
				if rows == 0 {
					continue
				}
				r.RenderedMessage = payload
			}
		}
		if sendErr == nil && r.Kind == "question" && r.SourceSubmissionID.Valid {
			qRow, qErr := m.q.GetQuestionBySource(ctx, r.SourceSubmissionID.String)
			if qErr == nil && qRow.Status != "open" {
				if err := m.q.SupersedeOutboxByID(ctx, r.ID); err != nil {
					return 0, err
				}
				continue
			}
			if qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
				return 0, qErr
			}
		}
		claimed := false
		progressAt := r.CreatedAt
		if sendErr == nil {
			batch, err := m.sendBatch(ctx, name, rt.bot, &r, frozen)
			if err != nil {
				return 0, err
			}
			sendErr, progressAt, claimed = batch.sendErr, batch.progressAt, batch.claimed
			if batch.more {
				blocked[r.Peer] = true
				rt.peerNextAt[r.Peer] = m.now().Add(m.batchPace)
				schedule(m.batchPace)
			}
			if sendErr == nil {
				continue
			}
		}
		wait, err := m.recordSendError(ctx, r, sendErr, progressAt, claimed)
		if err != nil {
			return 0, err
		}
		if wait > 0 {
			blocked[r.Peer] = true
			schedule(wait)
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return nextWake, nil
}

func unconfirmed(err error) error {
	if err == nil {
		return errors.New("platform did not confirm one message")
	}
	return err
}

func (m *Manager) recordSendError(ctx context.Context, r sqlc.ListPendingOutboxMessagesRow, err error, progressAt int64, claimed bool) (time.Duration, error) {
	if claimed {
		// Persist a known rejection even if shutdown has cancelled the sender.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
	}
	var uncertain int64
	delay := 5 * time.Second << min(r.Attempts, 6)
	if flood, ok := errors.AsType[*channel.RetryError](err); ok {
		delay = max(delay, flood.After)
	} else if claimed && !channel.DialFailed(err) && !errors.Is(err, channel.ErrPermanent) {
		uncertain = 1
	}
	if r.Kind == "feedback" {
		// A platform error can quote the private draft.
		if errors.Is(err, channel.ErrPermanent) {
			err = channel.ErrPermanent
		} else {
			err = errors.New("feedback reply delivery failed")
		}
	}
	now := m.now()
	expired := r.Attempts+1 >= minOutboxAttemptsBeforeExpiry && now.UnixMilli()-progressAt >= maxOutboxRetryAge.Milliseconds()
	if errors.Is(err, channel.ErrPermanent) || expired {
		return 0, m.q.FailOutboxMessage(ctx, sqlc.FailOutboxMessageParams{ID: r.ID, Reason: err.Error()})
	}
	if stored := m.q.SetOutboxError(ctx, sqlc.SetOutboxErrorParams{ID: r.ID, Uncertain: uncertain, RetryAt: now.Add(delay).UnixMilli(), Reason: err.Error()}); stored != nil {
		return 0, errors.Join(err, stored)
	}
	return delay, nil
}

// rememberQuestionMessage links a sent message to the question that its input asked.
func (m *Manager) rememberQuestionMessage(ctx context.Context, q *sqlc.Queries, submissionID, peer, remoteID string) error {
	if remoteID == "" {
		return nil
	}
	question, err := q.GetQuestionBySource(ctx, submissionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return q.AddQuestionMessage(ctx, sqlc.AddQuestionMessageParams{ChannelID: m.channelID, Peer: peer, RemoteID: remoteID, QuestionID: question.ID})
}

func (m *Manager) renderFrozen(ctx context.Context, r sqlc.ListPendingOutboxMessagesRow) (channel.Part, error) {
	if r.Kind == "file" {
		file, err := m.q.GetOutboxFile(ctx, sql.NullString{String: r.ID, Valid: true})
		if errors.Is(err, sql.ErrNoRows) {
			return channel.Part{}, fmt.Errorf("%w: file snapshot is no longer available", channel.ErrPermanent)
		}
		return channel.Part{File: &channel.File{Key: file.OperationKey, Name: file.Name, MimeType: file.MimeType, Size: file.Size.Int64, Body: file.Body}}, err
	}
	var part channel.Part
	err := json.Unmarshal([]byte(r.RenderedMessage), &part)
	return part, err
}

func (m *Manager) renderNew(ctx context.Context, bot channel.Bot, r sqlc.ListPendingOutboxMessagesRow) ([]channel.Part, error) {
	body, err := m.q.GetOutboxMessageBody(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	if r.Kind == "automation" {
		body = separateAutomationHeader(body)
	}
	parts, err := finalParts(bot, body, r.Reason)
	if err != nil {
		return nil, err
	}
	if policy := m.policy(r.Peer); policy != nil {
		if err := policy.DecorateReply(ctx, outboxMessage(r), &parts[len(parts)-1]); err != nil {
			return nil, err
		}
	}
	return parts, nil
}

func finalParts(bot channel.Bot, body, reason string) ([]channel.Part, error) {
	body = summarizeSpecBlocks(markdown.NormalizeNewlines(body))
	reply := channel.Reply{Status: "done", Answer: body}
	if reason != "" && body == "" {
		reply = channel.Reply{Status: "unanswered", Reason: "The request did not complete. See Web for details."}
	}
	if parts := bot.Parts(reply); len(parts) > 0 {
		return parts, nil
	}
	return nil, fmt.Errorf("%w: cannot render platform message", channel.ErrPermanent)
}

func outboxMessage(r sqlc.ListPendingOutboxMessagesRow) sqlc.OutboxMessage {
	return sqlc.OutboxMessage{ID: r.ID, SessionID: r.SessionID, SourceSubmissionID: r.SourceSubmissionID,
		Kind: r.Kind, Peer: r.Peer, ChannelContext: r.ChannelContext, Reason: r.Reason, CreatedAt: r.CreatedAt,
		RenderedMessage: r.RenderedMessage, Attempts: r.Attempts, RetryAt: r.RetryAt, Error: r.Error}
}

// separateAutomationHeader changes only the rendering view of a new row.
func separateAutomationHeader(body string) string {
	offset := 0
	for line := range strings.SplitAfterSeq(body, "\n") {
		offset += len(line)
		title := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if !strings.HasSuffix(title, ": changed") && !strings.HasSuffix(title, ": failed") {
			continue
		}
		if offset < len(body) && strings.TrimSpace(body[offset:]) != "" && !strings.HasPrefix(body[offset:], "\n") && !strings.HasPrefix(body[offset:], "\r\n") {
			return body[:offset] + "\n" + body[offset:]
		}
		break
	}
	return body
}

func (m *Manager) confirmDelivery(ctx context.Context, r sqlc.OutboxMessage, part channel.Part, receipt channel.Receipt) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	remoteID := receipt.MessageID
	remotes := []channel.RemoteMessage{}
	if remoteID != "" {
		remotes = append(remotes, channel.RemoteMessage{ID: remoteID, Kind: receipt.Kind})
	}
	encoded, err := json.Marshal(remotes)
	if err != nil {
		return err
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := m.q.WithTx(tx)
	now := sql.NullInt64{Int64: m.now().UnixMilli(), Valid: true}
	if err := q.MarkOutboxSent(ctx, sqlc.MarkOutboxSentParams{ID: r.ID, DeliveredAt: now, RemoteIds: string(encoded)}); err != nil {
		return err
	}
	if r.SourceSubmissionID.Valid && (r.Kind == "reply" || r.Kind == "question") {
		if err := m.rememberQuestionMessage(ctx, q, r.SourceSubmissionID.String, r.Peer, remoteID); err != nil {
			return err
		}
	}
	if policy := m.policy(r.Peer); policy != nil {
		if err := policy.Confirmed(ctx, q, r, part, receipt); err != nil {
			return err
		}
	}
	return tx.Commit()
}
