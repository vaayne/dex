package session

import (
	"context"

	"github.com/vaayne/dex/internal/engine"
)

// Both views use the same project access, Dream exclusion and admission target.
func (s *Service) contextTarget(ctx context.Context, botID string, id int64) (engine.Ref, engine.Options, error) {
	conv, err := s.nonDreamSession(ctx, botID, id)
	if err != nil {
		return engine.Ref{}, engine.Options{}, err
	}
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return engine.Ref{}, engine.Options{}, err
	}
	opts, err := s.admissionOptions(ctx, s.q, bot, conv)
	return engine.Ref{BotID: botID, ID: conv.ExecutionID.Int64}, opts, err
}

func (s *Service) ContextSnapshots(ctx context.Context, botID string, id int64) ([]engine.ContextSnapshot, bool, error) {
	ref, opts, err := s.contextTarget(ctx, botID, id)
	if err != nil || opts.CLI {
		return nil, opts.CLI, err
	}
	snapshots, err := s.engine.ContextSnapshots(ctx, ref)
	return snapshots, false, err
}
