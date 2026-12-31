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

// ChannelTarget returns version zero for a slot that has always used Bot Main.
func ChannelTarget(ctx context.Context, q *sqlc.Queries, owner, platform string) (sqlc.ChannelTarget, int64, error) {
	t, err := q.GetChannelTarget(ctx, sqlc.GetChannelTargetParams{BotID: owner, Platform: platform})
	if errors.Is(err, sql.ErrNoRows) {
		return sqlc.ChannelTarget{}, 0, nil
	}
	if err != nil || !t.ProjectID.Valid {
		return t, 0, err
	}
	id, err := ProjectChannelMain(ctx, q, t.ProjectID.String)
	return t, id, err
}

func ProjectChannelMain(ctx context.Context, q *sqlc.Queries, id string) (int64, error) {
	p, err := q.GetProject(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrChannelTarget
	}
	if err != nil {
		return 0, err
	}
	ok, err := q.ValidProjectMain(ctx, sqlc.ValidProjectMainParams{SessionID: p.MainSessionID, ProjectID: sql.NullString{String: id, Valid: true}})
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, ErrChannelTarget
	}
	return p.MainSessionID, nil
}
