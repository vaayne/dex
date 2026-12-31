package dbtest

import (
	"context"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// Channel connects a synthetic platform to the Bot Main in a test database.
func Channel(ctx context.Context, q *sqlc.Queries, botID, platform string) error {
	m, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: botID, ChannelKey: "main"})
	if err != nil {
		return err
	}
	_, err = q.CreateChannel(ctx, sqlc.CreateChannelParams{ID: botID, TargetSessionID: m.ID, Platform: platform})
	return err
}
