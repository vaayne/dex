package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"errors"

	"modernc.org/sqlite"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// The migration and live receipts must use the same digest. Register the
// function before SQLite opens any connections, including upgrade fixtures.
func init() {
	sqlite.MustRegisterDeterministicScalarFunction("dex_channel_source_hash", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		source, ok := args[0].(string)
		if !ok {
			return nil, errors.New("expected a channel source key")
		}
		hash := sha256.Sum256([]byte(source))
		return hash[:], nil
	})
}

var ErrChannelTarget = errors.New("invalid settings: channel target unavailable")

// A slot can be absent only before the first Bot Main is created.
func ChannelTarget(ctx context.Context, q *sqlc.Queries, owner, platform string) (sqlc.GetChannelTargetRow, error) {
	t, err := q.GetChannelTarget(ctx, sqlc.GetChannelTargetParams{OwnerBotID: owner, Platform: platform})
	if errors.Is(err, sql.ErrNoRows) {
		_, err = q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{BotID: owner, ChannelKey: "main"})
		if errors.Is(err, sql.ErrNoRows) {
			return t, nil
		}
		if err == nil {
			return t, ErrChannelTarget
		}
	}
	if err == nil && t.Valid == 0 {
		return t, ErrChannelTarget
	}
	return t, err
}
