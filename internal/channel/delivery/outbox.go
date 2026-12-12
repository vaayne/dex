package delivery

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/channel"
	"github.com/recally-io/dex/internal/db/sqlc"
)

const (
	minOutboxAttemptsBeforeExpiry = 20
	maxOutboxRetryAge             = 24 * time.Hour
)

func (m *Manager) flush(ctx context.Context, name string, bot channel.Bot) error {
	commands, err := m.q.ListChannelCommands(ctx, m.botID)
	if err != nil {
		return err
	}
	for _, c := range commands {
		if strings.HasPrefix(c.Peer, name+":") {
			if err := m.CompleteCommand(ctx, c.SourceKey); err != nil {
				return err
			}
		}
	}
	acks, err := m.q.ListChannelCommandReplies(ctx, sqlc.ListChannelCommandRepliesParams{BotID: m.botID, Prefix: sql.NullString{String: name + ":", Valid: true}})
	if err != nil {
		return err
	}
	for _, r := range acks {
		if err := m.queueCommandReply(ctx, bot, r); err != nil {
			return err
		}
	}
	replies, err := m.q.ListPendingOutboxMessages(ctx, sqlc.ListPendingOutboxMessagesParams{
		BotID: m.botID, Channel: sql.NullString{String: name, Valid: true}, Now: m.now().UnixMilli(),
	})
	if err != nil {
		return err
	}
	blocked := make(map[string]bool)
	for _, r := range replies {
		if blocked[r.Peer] {
			continue
		}
		if r.RetryAt > m.now().UnixMilli() {
			blocked[r.Peer] = true
			continue
		}
		part, err := m.renderMessage(ctx, bot, r)
		if err == nil {
			active, checkErr := m.q.CanSendOutbox(ctx, r.ID)
			if checkErr != nil {
				return checkErr
			}
			if !active {
				continue
			}
			var receipt channel.Receipt
			receipt, err = bot.Send(ctx, r.Peer, r.ID, part)
			if err == nil {
				if name == "wechat" || receipt.MessageID != "" {
					if err := m.confirmDelivery(ctx, r, part, receipt); err != nil {
						return err
					}
					continue
				}
				err = errors.New("platform did not confirm one message")
			}
		}
		delay := 5 * time.Second << min(r.Attempts, 6)
		if flood, ok := errors.AsType[*channel.RetryError](err); ok {
			delay = max(delay, flood.After)
		}
		if r.Kind == "feedback" {
			// A platform error can quote the private draft.
			if errors.Is(err, channel.ErrPermanent) {
				err = channel.ErrPermanent
			} else {
				err = errors.New("feedback reply delivery failed")
			}
		}
		expired := r.Attempts+1 >= minOutboxAttemptsBeforeExpiry && m.now().UnixMilli()-r.CreatedAt >= maxOutboxRetryAge.Milliseconds()
		if errors.Is(err, channel.ErrPermanent) || expired {
			if err := m.q.FailOutboxMessage(ctx, sqlc.FailOutboxMessageParams{ID: r.ID, Reason: err.Error()}); err != nil {
				return err
			}
			continue
		}
		if stored := m.q.SetOutboxError(ctx, sqlc.SetOutboxErrorParams{ID: r.ID, RetryAt: m.now().Add(delay).UnixMilli(), Reason: err.Error()}); stored != nil {
			return errors.Join(err, stored)
		}
		blocked[r.Peer] = true
	}
	return nil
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
	return q.AddQuestionMessage(ctx, sqlc.AddQuestionMessageParams{BotID: m.botID, Peer: peer, RemoteID: remoteID, QuestionID: question.ID})
}

func (m *Manager) renderMessage(ctx context.Context, bot channel.Bot, r sqlc.OutboxMessage) (channel.Part, error) {
	if r.Kind == "file" {
		file, err := m.q.GetOutboxFile(ctx, sql.NullString{String: r.ID, Valid: true})
		if errors.Is(err, sql.ErrNoRows) {
			return channel.Part{}, fmt.Errorf("%w: file snapshot is no longer available", channel.ErrPermanent)
		}
		return channel.Part{File: &channel.File{Key: file.OperationKey, Name: file.Name, MimeType: file.MimeType, Size: file.Size.Int64, Body: file.Body}}, err
	}
	if r.RenderedMessage != "" {
		var part channel.Part
		err := json.Unmarshal([]byte(r.RenderedMessage), &part)
		return part, err
	}
	body := r.Body
	if r.Kind == "automation" {
		body = separateAutomationHeader(body)
	}
	part, err := finalMessage(bot, body, r.Reason)
	if err != nil {
		return channel.Part{}, err
	}
	if policy := m.policy(r.Peer); policy != nil {
		if err := policy.DecorateReply(ctx, r, &part); err != nil {
			return channel.Part{}, err
		}
	}
	encoded, err := json.Marshal(part)
	if err != nil {
		return channel.Part{}, err
	}
	err = m.q.FreezeOutboxMessage(ctx, sqlc.FreezeOutboxMessageParams{ID: r.ID, RenderedMessage: string(encoded)})
	return part, err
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
