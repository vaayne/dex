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

// CreateRecoveryCode replaces the proof for the holder of a live token.
func CreateRecoveryCode(ctx context.Context, conn *sql.DB, token string) (string, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	if err = q.LockOperations(ctx); err != nil {
		return "", err
	}
	user, err := Authenticate(ctx, q, token)
	if err != nil {
		return "", err
	}
	code, err := saveRecoveryCode(ctx, q, user.ID, time.Now())
	if err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return code, nil
}

// Recover consumes an independent proof and replaces all login credentials.
func Recover(ctx context.Context, conn *sql.DB, code string) (token, replacement string, err error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	if err = q.LockOperations(ctx); err != nil {
		return "", "", err
	}
	now := time.Now()
	digest := sha256.Sum256([]byte(code))
	id, err := q.ConsumeRecoveryCode(ctx, sqlc.ConsumeRecoveryCodeParams{Digest: digest[:], ExpiresAt: now.UnixMilli()})
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrDenied
	}
	if err != nil {
		return "", "", err
	}
	if err = q.InvalidateAccountLogin(ctx, id); err != nil {
		return "", "", err
	}
	if err := rotateInstallationToken(ctx, q, id, now.UnixMilli()); err != nil {
		return "", "", err
	}
	token, err = issueToken(ctx, q, id, now.UnixMilli())
	if err != nil {
		return "", "", err
	}
	replacement, err = saveRecoveryCode(ctx, q, id, now)
	if err != nil {
		return "", "", err
	}
	if err = q.RecordAccessChange(ctx, sqlc.RecordAccessChangeParams{
		ActorID: id, UserID: id, Action: "recover", Kind: "user", ResourceID: id, CreatedAt: now.UnixMilli(),
	}); err != nil {
		return "", "", err
	}
	if err = tx.Commit(); err != nil {
		return "", "", err
	}
	return token, replacement, nil
}

func saveRecoveryCode(ctx context.Context, q *sqlc.Queries, id string, now time.Time) (string, error) {
	code := newRecoveryCode()
	return code, storeRecoveryCode(ctx, q, id, code, now)
}

func newRecoveryCode() string {
	return rand.Text() + rand.Text()
}

func storeRecoveryCode(ctx context.Context, q *sqlc.Queries, id, code string, now time.Time) error {
	digest := sha256.Sum256([]byte(code))
	return q.SaveRecoveryCode(ctx, sqlc.SaveRecoveryCodeParams{
		UserID: id, Digest: digest[:], ExpiresAt: now.AddDate(1, 0, 0).UnixMilli(),
	})
}
