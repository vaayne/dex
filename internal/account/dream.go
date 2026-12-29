package account

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

func dreamToolUser(ctx context.Context, q *sqlc.Queries, user string, call engine.TaskContext) (string, error) {
	conv, src, err := session.ToolSource(ctx, q, call)
	if err != nil {
		return "", cliScopeError(err)
	}
	if conv.UserID != user || src.Source != db.SourceDream || call.AccountOrigin != "dream" || call.AccountSource != "dex:"+call.BotID+"/dream/"+src.ID {
		return "", ErrDenied
	}
	if err := session.CheckToolWrite(ctx, q, conv, src); err != nil {
		return "", err
	}
	if err := checkDreamReceipt(ctx, q, conv, src.ID, call.AccountGrant); err != nil {
		return "", err
	}
	return user, authorizeChatModel(ctx, q, user, call.BotID, call.AccountModel, call.AccountGrant)
}

func checkDreamReceipt(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, id, grant string) error {
	binding, err := q.AccountWebInput(ctx, sqlc.AccountWebInputParams{ID: id, SessionID: conv.ID, UserID: conv.UserID})
	if err != nil {
		return cliScopeError(err)
	}
	var pinned session.AccountWebGrant
	if err := json.Unmarshal([]byte(binding.Grant), &pinned); err != nil || pinned.DreamEpoch == nil || pinned.Grant != grant {
		return ErrDenied
	}
	return checkDream(ctx, q, conv, id, pinned)
}

func (c *Chat) PinDream(ctx context.Context, q *sqlc.Queries, conv sqlc.Session) (session.AccountWebGrant, error) {
	if conv.UserID != c.user || conv.AbortPending != 0 {
		return session.AccountWebGrant{}, ErrDenied
	}
	epoch, err := accountAdminEpoch(ctx, q, c.user)
	if err != nil {
		return session.AccountWebGrant{}, err
	}
	bot, err := q.GetBot(ctx, conv.BotID)
	if err != nil {
		return session.AccountWebGrant{}, err
	}
	if bot.OwnerID != c.user {
		return session.AccountWebGrant{}, ErrDenied
	}
	ref, input, err := resolveSessionInput(ctx, q, c.user, conv)
	if err != nil {
		return session.AccountWebGrant{}, err
	}
	input, err = c.pinSessionInput(ctx, q, conv, ref, input)
	if err != nil {
		return session.AccountWebGrant{}, err
	}
	return session.AccountWebGrant{Options: input.Options, Grant: input.ChatGrant, DreamEpoch: &epoch}, nil
}

func checkDream(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, id string, pinned session.AccountWebGrant) error {
	epoch, err := accountAdminEpoch(ctx, q, conv.UserID)
	if err != nil {
		return err
	}
	if epoch != *pinned.DreamEpoch || conv.AbortPending != 0 {
		return ErrDenied
	}
	src, err := q.GetSubmission(ctx, id)
	if err != nil {
		return cliScopeError(err)
	}
	if src.SessionID != conv.ID || src.UserID != conv.UserID || src.Source != db.SourceDream {
		return ErrDenied
	}
	bot, err := q.GetBot(ctx, conv.BotID)
	if err != nil {
		return cliScopeError(err)
	}
	if bot.OwnerID != conv.UserID || bot.DeletedAt.Valid {
		return ErrDenied
	}
	runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: conv.UserID, BotID: conv.BotID})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	if pinned.Options.CLI {
		var auth chatAuthorization
		if err := json.Unmarshal([]byte(pinned.Grant), &auth); err != nil || auth.CLI == nil {
			return ErrDenied
		}
		_, err := auth.CLI.provider(ctx, q, conv.UserID, runtime)
		return err
	}
	return authorizeChatModel(ctx, q, conv.UserID, runtime, pinned.Options.Model, pinned.Grant)
}
