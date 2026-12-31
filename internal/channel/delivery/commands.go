package delivery

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/channel"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/session"
)

// CommandReceived reports whether the globally keyed command receipt exists.
// It does not execute the command or authorize a replay; Receive does that.
func (m *Manager) CommandReceived(ctx context.Context, source string) (bool, error) {
	_, err := m.q.GetChannelCommand(ctx, source)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Receive stores one update or executes a shared command. A repeated source has no effect.
func (m *Manager) Receive(ctx context.Context, peer, source string, msg session.Message) error {
	policy := m.policy(peer)
	if policy != nil {
		if err := policy.AdmitInput(peer); err != nil {
			return err
		}
	}
	if !strings.Contains(peer, ":") || strings.Contains(peer, "/") || source == "" || msg.ChannelContext.AccountID == "" {
		return errors.New("invalid channel peer, account, or source")
	}
	if len(msg.Attachments) > 10 {
		return errors.New("a message can have at most 10 attachments")
	}
	if received, err := m.ReceivedSource(ctx, source); err != nil {
		return err
	} else if received {
		return nil
	}
	_, err := m.q.GetChannelCommand(ctx, source)
	if err == nil {
		return m.CompleteCommand(ctx, source)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	cmd := strings.TrimSpace(msg.Content)
	isFeedback := channel.IsFeedbackCommand(cmd)
	basicCommand := cmd == "/clear" || cmd == "/new" || cmd == "/stop" || cmd == "/help"
	platformCommand := policy != nil && policy.IsCommand(cmd)
	isCommand := isFeedback || basicCommand || platformCommand
	if !isCommand || msg.AlbumSource != "" || len(msg.Attachments) > 0 {
		return m.sessions.AcceptMessage(ctx, m.channelID, peer, source, msg)
	}
	target, err := msg.ChannelContext.Binding(ctx, m.q, m.channelID, peer)
	if err != nil {
		return err
	}
	if target.IsProject != 0 && !strings.HasPrefix(cmd, "/answer ") {
		return nil
	}
	if policy != nil {
		if err := policy.RequirePairedChannel(ctx, m.q, peer, msg.ChannelContext); err != nil {
			return err
		}
	} else if err := m.pairingCheck(ctx, m.q, m.channelID, peer, msg.ChannelContext.AccountID); err != nil {
		return err
	}
	identity, err := json.Marshal(msg.ChannelContext)
	if err != nil {
		return err
	}
	if isFeedback {
		answer := feedbackReply(cmd)
		if err := m.q.CreateFeedbackCommand(ctx, sqlc.CreateFeedbackCommandParams{ChannelID: m.channelID, SourceKey: source, Peer: peer, ChannelContext: string(identity), Answer: answer, ReceivedAt: session.ChannelReceiptAt(ctx)}); err != nil {
			return err
		}
		m.Notify(peer)
		return nil
	}
	if err = m.q.CreateChannelCommand(ctx, sqlc.CreateChannelCommandParams{ChannelID: m.channelID, SourceKey: source, Peer: peer, ChannelKey: session.MainKey, Command: cmd, ChannelContext: string(identity), ReceivedAt: session.ChannelReceiptAt(ctx)}); err != nil {
		return err
	}
	return m.CompleteCommand(ctx, source)
}

// CompleteCommand processes a stored command. The caller must first commit its receipt.
func (m *Manager) CompleteCommand(ctx context.Context, source string) error {
	// Polling and the outbox can replay the same command. Never hold a bot-wide
	// lock while the command calls a target Session.
	owned := make(chan struct{})
	for {
		m.mu.Lock()
		prior := m.commands[source]
		if prior == nil {
			m.commands[source] = owned
			m.mu.Unlock()
			break
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-prior:
		}
	}
	defer func() {
		m.mu.Lock()
		delete(m.commands, source)
		close(owned)
		m.mu.Unlock()
	}()
	c, err := m.q.GetChannelCommand(ctx, source)
	if err != nil {
		return err
	}
	if c.ChannelID != m.channelID || c.Completed != 0 || c.DeliveredAt.Valid {
		return nil
	}
	runShared := func(ctx context.Context, targetID int64) (string, error) {
		return m.runSharedCommand(ctx, c, targetID)
	}
	var answer string
	wake := true
	if policy := m.policy(c.Peer); policy != nil {
		answer, wake, err = policy.RunCommand(ctx, c, runShared)
	} else {
		answer, err = runShared(ctx, 0)
	}
	if errors.Is(err, session.ErrChannelUnauthorized) {
		return nil // The command cannot take effect or get a reply.
	}
	if err != nil {
		return err
	}
	if err := m.q.CompleteChannelCommand(ctx, sqlc.CompleteChannelCommandParams{Answer: answer, SourceKey: c.SourceKey}); err != nil {
		return err
	}
	if wake {
		m.Notify(c.Peer)
	}
	return nil
}

func (m *Manager) runSharedCommand(ctx context.Context, c sqlc.ChannelCommand, targetID int64) (string, error) {
	// A saved Stop answer means the withdrawal already committed.
	if c.Command == "/stop" && c.Answer != "" {
		return c.Answer, nil
	}
	switch c.Command {
	case "/clear", "/new", "/stop":
	default:
		return "/clear clears the main timeline's context. It takes no text. /new does the same. /stop stops the main answer and its background work. /feedback prepares a public GitHub issue draft. /help shows these commands.", nil
	}
	var actor session.ChannelContext
	if err := json.Unmarshal([]byte(c.ChannelContext), &actor); err != nil {
		return "", err
	}
	binding, err := actor.Binding(ctx, m.q, m.channelID, c.Peer)
	if err != nil {
		return "", err
	}
	if binding.IsProject != 0 || (targetID != 0 && targetID != binding.TargetSessionID) {
		return "", session.ErrChannelUnauthorized
	}
	targetID = binding.TargetSessionID
	if c.Command == "/stop" {
		const answer = "Stop requested. Earlier actions are not undone. Processes and remote work may continue."
		return answer, m.sessions.StopChannelCommand(ctx, binding.TargetBot, targetID, c.SourceKey, answer)
	}
	// Rows saved before /clear existed hold /new.
	err = m.sessions.Clear(ctx, binding.TargetBot, targetID, "channel:"+c.SourceKey, c.Peer, "")
	if errors.Is(err, session.ErrSessionBusy) {
		return "Context not cleared. The main timeline is busy. Wait for the reply or stop it, then send /clear again.", nil
	}
	return "Context cleared.", err
}

// QueueChannelNotice records a platform acknowledgement without a model input.
func (m *Manager) QueueChannelNotice(ctx context.Context, peer, source string, identity session.ChannelContext, body string) error {
	if err := m.PinChannel(ctx, peer, source, &identity); err != nil {
		return err
	}
	target, err := m.sessions.ChannelCommandTarget(ctx, m.channelID, peer, identity)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(identity)
	if err != nil {
		return err
	}
	id := "notice:" + source
	if _, err := m.q.InsertOutboxMessage(ctx, sqlc.InsertOutboxMessageParams{
		ID: id, EventID: id, ChannelID: m.channelID, SessionID: target.ID,
		Kind: "control", Peer: peer, ChannelContext: string(encoded), Body: body,
		Status: "pending", CreatedAt: time.Now().UnixMilli(),
	}); err != nil {
		return err
	}
	m.Notify(peer)
	return nil
}

func (m *Manager) queueCommandReply(ctx context.Context, bot channel.Bot, r sqlc.ChannelCommand) error {
	now := m.now().UnixMilli()
	if r.Answer == "" {
		return m.q.MarkChannelCommandDelivered(ctx, sqlc.MarkChannelCommandDeliveredParams{SourceKey: r.SourceKey, DeliveredAt: sql.NullInt64{Int64: now, Valid: true}})
	}
	var actor session.ChannelContext
	if err := json.Unmarshal([]byte(r.ChannelContext), &actor); err != nil {
		return err
	}
	target, err := m.sessions.ChannelCommandTarget(ctx, m.channelID, r.Peer, actor)
	if err != nil {
		return err
	}
	kind := "control"
	if r.Command == channel.FeedbackCommand {
		kind = "feedback"
	}
	var parts []channel.Part
	if kind == "feedback" {
		// The private draft is not part of Web history. Never send an extract of it.
		parts = bot.Parts(channel.Reply{Status: "done", Answer: r.Answer})
		if len(parts) != 1 {
			parts, err = finalParts(bot, feedbackTooLong, "")
			if err == nil && len(parts) != 1 {
				return fmt.Errorf("%w: cannot render private draft notice", channel.ErrPermanent)
			}
		}
	} else {
		parts, err = finalParts(bot, r.Answer, "")
	}
	if err != nil {
		return err
	}
	if policy := m.policy(r.Peer); policy != nil && kind == "control" {
		if err := policy.DecorateCommandReply(ctx, r, target, &parts[len(parts)-1]); err != nil {
			return err
		}
	}
	encoded, err := renderedMessage(parts)
	if err != nil {
		return err
	}
	params := sqlc.InsertOutboxMessageParams{
		ID: r.SourceKey, EventID: "control:" + r.SourceKey, ChannelID: m.channelID, SessionID: target.ID,
		Kind: kind, Peer: r.Peer, ChannelContext: r.ChannelContext, RenderedMessage: encoded,
		Status: "pending", CreatedAt: now,
	}
	_, err = m.q.InsertOutboxMessage(ctx, params)
	return err
}

// PinChannel records the binding before media downloads and other deferred work.
func (m *Manager) PinChannel(ctx context.Context, peer, source string, actor *session.ChannelContext) error {
	platform, _, _ := strings.Cut(peer, ":")
	digest := sha256.Sum256([]byte(source))
	receipt, err := m.q.PinChannelReceipt(ctx, sqlc.PinChannelReceiptParams{ChannelID: m.channelID, Platform: platform, SourceHash: digest[:]})
	if errors.Is(err, sql.ErrNoRows) {
		return session.ErrChannelUnauthorized
	}
	if err != nil {
		return err
	}
	target, err := db.ChannelTarget(ctx, m.q, m.channelID, platform)
	if err != nil {
		return err
	}
	if receipt.ChannelID.String != m.channelID || receipt.Platform != platform || receipt.Version != target.Version || (session.ChannelReceiptAt(ctx) > 0 && session.ChannelReceiptAt(ctx) <= target.ChangedAt) {
		return session.ErrChannelUnauthorized
	}
	actor.UploadBot = target.TargetBot
	actor.ChannelID = m.channelID
	actor.TargetID = target.TargetSessionID
	actor.BindingVersion = target.Version
	return nil
}
