package account

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// InitializeInstallation links the existing dex token to the initial admin.
// A restart keeps revoked credentials revoked.
func InitializeInstallation(ctx context.Context, conn *sql.DB, configured string) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	if err := q.LockOperations(ctx); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	if err := q.EnsureInitialAccountBot(ctx, now); err != nil {
		return err
	}

	token, err := q.ReadUnlinkedInstallationToken(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		create, err := q.CanCreateInstallationToken(ctx)
		if err != nil {
			return err
		}
		if create.Valid && create.Bool {
			token = rand.Text() + rand.Text()
			if err := q.CreateAccessTokenIfMissing(ctx, token); err != nil {
				return err
			}
		}
	} else if err != nil {
		return err
	}
	if token != "" {
		digest := sha256.Sum256([]byte(token))
		if err := q.ImportInstallationToken(ctx, sqlc.ImportInstallationTokenParams{Digest: digest[:], CreatedAt: now}); err != nil {
			return err
		}
		owner, err := Authenticate(ctx, q, token)
		if err != nil {
			return err
		}
		if owner.ID != "owner" {
			return ErrDenied
		}
		if err := q.LinkInstallationToken(ctx, digest[:]); err != nil {
			return err
		}
	}

	var override []byte
	if configured != "" {
		digest := sha256.Sum256([]byte(configured))
		override = digest[:]
	}
	if err := q.RevokeOtherConfiguredTokens(ctx, sqlc.RevokeOtherConfiguredTokensParams{Now: sql.NullInt64{Int64: now, Valid: true}, Digest: override}); err != nil {
		return err
	}
	if override != nil {
		if err := q.ImportConfiguredToken(ctx, sqlc.ImportConfiguredTokenParams{Digest: override, CreatedAt: now}); err != nil {
			return err
		}
	}
	return tx.Commit()
}
