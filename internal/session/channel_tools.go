package session

import (
	"cmp"
	"context"
	"errors"

	"github.com/vaayne/dex/internal/engine"
)

var errChannelToolCaller = errors.New("channel management needs a live owner input in Main or a Session")

// ChannelToolCaller returns the session of a live owner call. Web and paired private chats are equivalent.
func (s *Service) ChannelToolCaller(ctx context.Context, r engine.TaskContext) (int64, error) {
	return s.ownerToolCaller(ctx, r, errChannelToolCaller)
}

func (s *Service) ownerToolCaller(ctx context.Context, r engine.TaskContext, denied error) (int64, error) {
	conv, source, err := liveToolSource(ctx, s.q, r)
	if err != nil || !s.ownerInput(source) {
		return 0, denied
	}
	if dreaming, err := InDream(ctx, s.q, conv); err != nil || dreaming {
		return 0, cmp.Or(err, denied)
	}
	return conv.ID, nil
}

var errPluginToolCaller = errors.New("plugin management needs a live Owner input in a regular Session")

// PluginToolCaller applies the same receipt and Session checks as channel management.
func (s *Service) PluginToolCaller(ctx context.Context, r engine.TaskContext) error {
	_, err := s.ownerToolCaller(ctx, r, errPluginToolCaller)
	return err
}

func (s *Service) PreviewCaller(ctx context.Context, r engine.TaskContext) error {
	_, err := s.ownerToolCaller(ctx, r, errors.New("expose requires a live Owner request"))
	return err
}
