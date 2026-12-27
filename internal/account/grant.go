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

// ChangeSharing removes all prior grants before a resource can become private.
func ChangeSharing(ctx context.Context, conn *sql.DB, owner, kind, id, action string) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	now := time.Now().UnixMilli()
	at := sql.NullInt64{Int64: now, Valid: true}
	p := sqlc.ShareBotParams{ID: id, OwnerID: owner}
	if action == "share" {
		p.Shareable = 1
	}
	var n int64
	switch {
	case action == "archive" && kind == "bot":
		n, err = q.ArchiveAccountBot(ctx, sqlc.ArchiveAccountBotParams{ID: id, UserID: owner, Now: at})
	case action != "share" && action != "unshare":
		return ErrDenied
	case kind == "bot":
		n, err = q.ShareBot(ctx, p)
	case kind == "provider":
		n, err = q.ShareProvider(ctx, sqlc.ShareProviderParams(p))
	case kind == "runner":
		n, err = q.ShareRunner(ctx, sqlc.ShareRunnerParams(p))
	}
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrDenied
	}
	if action != "share" {
		count, err := q.RevokeAllGrants(ctx, sqlc.RevokeAllGrantsParams{Kind: kind, ResourceID: id, RevokedAt: at})
		if err != nil {
			return err
		}
		if count > 0 && kind == "runner" {
			if err = q.QuarantineRunner(ctx, id); err != nil {
				return err
			}
		}
	}
	if err = q.RecordAccessChange(ctx, sqlc.RecordAccessChangeParams{ActorID: owner, UserID: owner, Kind: kind, ResourceID: id, Action: action, CreatedAt: now}); err != nil {
		return err
	}
	return tx.Commit()
}
