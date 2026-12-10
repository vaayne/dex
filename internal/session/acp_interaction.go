package session

import (
	"context"
	"errors"
	"uuid"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/engine"
)

var ErrAcpInteractionClosed = errors.New("the ACP interaction is no longer active")

type acpInteraction struct {
	botID string
	ctx   context.Context
	view  engine.AcpInteraction
	done  chan engine.AcpInteractionAnswer
}

func (s *Service) waitAcpInteraction(ctx context.Context, botID string, sessionID int64, view engine.AcpInteraction) engine.AcpInteractionAnswer {
	view.ID = uuid.NewV7().String()
	pending := &acpInteraction{botID: botID, ctx: ctx, view: view, done: make(chan engine.AcpInteractionAnswer, 1)}
	active := &s.sessionGate(sessionID).interaction
	if ctx.Err() != nil || !active.CompareAndSwap(nil, pending) {
		return engine.AcpInteractionAnswer{Action: "cancel"}
	}
	s.Changes.Publish(change.TopicSessions, change.TopicBoard)
	s.signal(sessionID)
	defer func() {
		if active.CompareAndSwap(pending, nil) {
			s.Changes.Publish(change.TopicSessions, change.TopicBoard)
			s.signal(sessionID)
		}
	}()
	select {
	case answer := <-pending.done:
		return answer
	case <-ctx.Done():
		return engine.AcpInteractionAnswer{Action: "cancel"}
	}
}

// AcpInteraction returns a request only for the writable Web session that owns it.
func (s *Service) AcpInteraction(botID string, c Session) *engine.AcpInteraction {
	if !c.Writable || !Writable(c.ChannelKey) {
		return nil
	}
	pending := s.sessionGate(c.ID).interaction.Load()
	if pending == nil || pending.botID != botID || pending.ctx.Err() != nil {
		return nil
	}
	return &pending.view
}

// ResolveAcpInteraction validates and claims one response for the authenticated session.
func (s *Service) ResolveAcpInteraction(botID string, c Session, answer engine.AcpInteractionAnswer) error {
	if !c.Writable || !Writable(c.ChannelKey) {
		return ErrAcpInteractionClosed
	}
	active := &s.sessionGate(c.ID).interaction
	pending := active.Load()
	if pending == nil || pending.botID != botID || pending.view.ID != answer.InteractionID || pending.ctx.Err() != nil {
		return ErrAcpInteractionClosed
	}
	if !pending.view.Accepts(answer) {
		return engine.ErrInvalidInput
	}
	if !active.CompareAndSwap(pending, nil) {
		return ErrAcpInteractionClosed
	}
	s.Changes.Publish(change.TopicSessions, change.TopicBoard)
	s.signal(c.ID)
	pending.done <- answer
	return nil
}
