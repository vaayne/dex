package account

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strings"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// Create returns the initial token once, after the personal Bot and audit record commit.
func Create(ctx context.Context, conn *sql.DB, actor, name, role string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 128 || (role != "admin" && role != "user") {
		return "", ErrDenied
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	id, bot := uuid.NewV7().String(), uuid.NewV7().String()
	now := time.Now().UnixMilli()
	n, err := q.CreateAccount(ctx, sqlc.CreateAccountParams{ID: id, Name: name, Role: role, BotID: bot, Now: now, ActorID: actor})
	if err != nil {
		return "", err
	}
	if n != 1 {
		return "", ErrDenied
	}
	if err = q.CreatePersonalBot(ctx, sqlc.CreatePersonalBotParams{ID: bot, Name: "Dex", OwnerID: id, CreatedAt: now}); err != nil {
		return "", err
	}
	token := rand.Text() + rand.Text()
	digest := sha256.Sum256([]byte(token))
	if err = q.StoreUserToken(ctx, sqlc.StoreUserTokenParams{Digest: digest[:], UserID: id, CreatedAt: now}); err != nil {
		return "", err
	}
	if err = q.RecordAccessChange(ctx, sqlc.RecordAccessChangeParams{ActorID: actor, UserID: id, Action: "create", Kind: "user", ResourceID: id, CreatedAt: now}); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return token, nil
}

func Authenticate(ctx context.Context, q *sqlc.Queries, token string) (sqlc.AuthenticateUserRow, error) {
	digest := sha256.Sum256([]byte(token))
	user, err := q.AuthenticateUser(ctx, digest[:])
	if errors.Is(err, sql.ErrNoRows) {
		return user, ErrDenied
	}
	return user, err
}
