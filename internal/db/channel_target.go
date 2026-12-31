package db

import (
	"context"
	"database/sql"
	"errors"

	"github.com/vaayne/dex/internal/db/sqlc"
)

var ErrChannelTarget = errors.New("invalid settings: channel target unavailable")

func ChannelTarget(ctx context.Context, q *sqlc.Queries, channelID, platform string) (sqlc.GetChannelTargetRow, error) {
	t, err := q.GetChannelTarget(ctx, sqlc.GetChannelTargetParams{ID: channelID, Platform: platform})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && t.Valid == 0) {
		return t, ErrChannelTarget
	}
	return t, err
}
