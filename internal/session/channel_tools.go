package session

import (
	"cmp"
	"context"
	"errors"

	"github.com/recally-io/dex/internal/engine"
)

var errChannelToolCaller = errors.New("channel management needs a live owner input in Main or a Session")

// ChannelToolCaller returns the session of a live owner call. Web and paired private chats are equivalent.
func (s *Service) ChannelToolCaller(ctx context.Context, r engine.TaskContext) (int64, error) {
	conv, source, err := liveToolSource(ctx, s.q, r)
	if err != nil || !s.ownerInput(source) {
		return 0, errChannelToolCaller
	}
	if dreaming, err := InDream(ctx, s.q, conv); err != nil || dreaming {
		return 0, cmp.Or(err, errChannelToolCaller)
	}
	return conv.ID, nil
}
