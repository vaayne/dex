// Package account controls access to shared resources.
package account

import (
	"context"
	"database/sql"
	"errors"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/db/sqlc"
)

var ErrDenied = errors.New("resource access denied")

type Grant struct {
	Actor, User, Kind, ID string
}

// Set keeps the access decision, workspace allocation and audit record atomic.
func (g Grant) Set(ctx context.Context, conn *sql.DB, allow bool) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	now := time.Now().UnixMilli()
	action := "grant"
	var n int64
	if allow {
		n, err = q.GrantResource(ctx, sqlc.GrantResourceParams{ActorID: g.Actor, UserID: g.User, Kind: g.Kind, ResourceID: g.ID, Now: now})
	} else {
		action = "revoke"
		n, err = q.RevokeResource(ctx, sqlc.RevokeResourceParams{ActorID: g.Actor, UserID: g.User, Kind: g.Kind, ResourceID: g.ID, Now: sql.NullInt64{Int64: now, Valid: true}})
	}
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrDenied
	}
	if allow && g.Kind == "bot" {
		if err = q.EnsureWorkspace(ctx, sqlc.EnsureWorkspaceParams{BotID: g.ID, UserID: g.User, RuntimeID: uuid.NewV7().String()}); err != nil {
			return err
		}
	}
	if !allow && g.Kind == "runner" {
		if err = q.QuarantineRunner(ctx, g.ID); err != nil {
			return err
		}
	}
	if err = q.RecordAccessChange(ctx, sqlc.RecordAccessChangeParams{ActorID: g.Actor, UserID: g.User, Kind: g.Kind, ResourceID: g.ID, Action: action, CreatedAt: now}); err != nil {
		return err
	}
	return tx.Commit()
}
