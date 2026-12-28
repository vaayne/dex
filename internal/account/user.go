package account

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/host/workspacelock"
)

// Create reserves the name. Only the claimant receives an account credential.
func Create(ctx context.Context, conn *sql.DB, actor, name, role string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 128 || (role != "admin" && role != "user") {
		return "", ErrDenied
	}
	code := rand.Text()
	digest := sha256.Sum256([]byte(code))
	now := time.Now()
	n, err := sqlc.New(conn).StoreClaim(ctx, sqlc.StoreClaimParams{
		Digest: digest[:], Name: name, Role: role, ActorID: actor,
		Now: now.UnixMilli(), ExpiresAt: now.Add(15 * time.Minute).UnixMilli(),
	})
	if err != nil {
		return "", err
	}
	if n != 1 {
		return "", ErrDenied
	}
	return code, nil
}

// Claim commits code consumption, account creation and token issuance together.
func Claim(ctx context.Context, conn *sql.DB, code string) (string, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	// Check expiry after waiting for any other writer.
	if err = q.LockOperations(ctx); err != nil {
		return "", err
	}
	now := time.Now().UnixMilli()
	digest := sha256.Sum256([]byte(code))
	claim, err := q.ConsumeClaim(ctx, sqlc.ConsumeClaimParams{Digest: digest[:], ExpiresAt: now})
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDenied
	}
	if err != nil {
		return "", err
	}
	actor, name, role := claim.IssuedBy, claim.Name, claim.Role
	id, bot := uuid.NewV7().String(), uuid.NewV7().String()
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
	token, err := issueToken(ctx, q, id, now)
	if err != nil {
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

// OpenDevice exchanges an account credential for one browser session.
func OpenDevice(ctx context.Context, q *sqlc.Queries, access string) (string, error) {
	token := rand.Text() + rand.Text()
	digest := sha256.Sum256([]byte(token))
	accessDigest := sha256.Sum256([]byte(access))
	n, err := q.OpenDeviceSession(ctx, sqlc.OpenDeviceSessionParams{
		NewDigest: digest[:], AccessDigest: accessDigest[:], NewExpiry: time.Now().Add(400 * 24 * time.Hour).UnixMilli(),
	})
	if err != nil {
		return "", err
	}
	if n != 1 {
		return "", ErrDenied
	}
	return token, nil
}

func CloseDevice(ctx context.Context, q *sqlc.Queries, token string) error {
	digest := sha256.Sum256([]byte(token))
	return q.RevokeUserToken(ctx, digest[:])
}

// Update changes only the selected field. A role change cannot enable a suspended account.
func Update(ctx context.Context, conn *sql.DB, actor, user, role string, disabled *bool) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	now := time.Now().UnixMilli()
	action := "role:" + role
	params := sqlc.ChangeUserAccessParams{ActorID: actor, UserID: user, Now: sql.NullInt64{Int64: now, Valid: true}, Suspend: -1}
	switch {
	case disabled != nil && role == "":
		params.Suspend, action = 0, "enable"
		if *disabled {
			params.Suspend, action = 1, "disable"
		}
	case disabled == nil && (role == "admin" || role == "user"):
		params.NewRole = sql.NullString{String: role, Valid: true}
	default:
		return ErrDenied
	}
	n, err := q.ChangeUserAccess(ctx, params)
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrDenied
	}
	if err = q.RecordAccessChange(ctx, sqlc.RecordAccessChangeParams{ActorID: actor, UserID: user, Action: action, Kind: "user", ResourceID: user, CreatedAt: now}); err != nil {
		return err
	}
	return tx.Commit()
}

// Initialize asks the original owner to save a recovery code before it
// enables accounts. The offline caller confirms through a private channel.
func Initialize(ctx context.Context, dir string, confirm func(string) error) (_ string, err error) {
	if confirm == nil {
		return "", ErrDenied
	}
	lock, err := workspacelock.Acquire(dir)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, workspacelock.Release(lock)) }()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	q := sqlc.New(conn)
	if err := enrollmentAllowed(ctx, q); err != nil {
		return "", err
	}
	code := newRecoveryCode()
	if err := confirm(code); err != nil {
		return "", err
	}
	return initialize(ctx, conn, code)
}

func enrollmentAllowed(ctx context.Context, q *sqlc.Queries) error {
	legacy, err := q.LegacyAccessAllowed(ctx)
	if err != nil {
		return err
	}
	if !legacy.Valid || !legacy.Bool {
		return ErrDenied
	}
	return nil
}

func initialize(ctx context.Context, conn *sql.DB, code string) (string, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	if err = q.LockOperations(ctx); err != nil {
		return "", err
	}
	if err = enrollmentAllowed(ctx, q); err != nil {
		return "", err
	}
	now := time.Now()
	if err = q.CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: "default", Name: "Dex", CreatedAt: now.UnixMilli()}); err != nil {
		return "", err
	}
	if err = q.SeedOwnerAccountPreferences(ctx); err != nil {
		return "", err
	}
	if err = storeRecoveryCode(ctx, q, "owner", code, now); err != nil {
		return "", err
	}
	if err = q.RejectLegacyUserInputs(ctx, sqlc.RejectLegacyUserInputsParams{Reason: sql.NullString{String: ErrDenied.Error(), Valid: true}, Now: sql.NullInt64{Int64: now.UnixMilli(), Valid: true}}); err != nil {
		return "", err
	}
	token, err := issueToken(ctx, q, "owner", now.UnixMilli())
	if err != nil {
		return "", err
	}
	if err = q.RecordAccessChange(ctx, sqlc.RecordAccessChangeParams{ActorID: "owner", UserID: "owner", Action: "initialize", Kind: "user", ResourceID: "owner", CreatedAt: now.UnixMilli()}); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return token, nil
}

func issueToken(ctx context.Context, q *sqlc.Queries, id string, now int64) (string, error) {
	token := rand.Text() + rand.Text()
	digest := sha256.Sum256([]byte(token))
	if err := q.StoreUserToken(ctx, sqlc.StoreUserTokenParams{Digest: digest[:], UserID: id, CreatedAt: now,
		ExpiresAt: sql.NullInt64{Int64: time.UnixMilli(now).Add(400 * 24 * time.Hour).UnixMilli(), Valid: true},
	}); err != nil {
		return "", err
	}
	return token, nil
}
