package session

import (
	"context"

	"github.com/recally-io/dex/internal/engine"
)

// ToolNotifyUser returns only the Outbox ID of a queued notice.
func (s *Service) ToolNotifyUser(ctx context.Context, r engine.TaskContext, a NotifyUserArgs) (string, error) {
	res, err := s.ToolNotify(ctx, r, a)
	return res.OutboxID, err
}
