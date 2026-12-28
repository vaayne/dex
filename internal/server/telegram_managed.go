package server

import (
	"context"
	"database/sql"
	"errors"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func (h *accountHandler) SetTelegramManager(ctx context.Context, req api.SetTelegramManagerRequestObject) (api.SetTelegramManagerResponseObject, error) {
	if req.Body == nil || req.Body.Token == nil {
		return nil, errInvalid
	}
	if err := h.Telegram.SetManager(ctx, accountID(ctx), *req.Body.Token); err != nil {
		return nil, err
	}
	return api.SetTelegramManager200JSONResponse(ok), nil
}

func (h *accountHandler) telegramManagerWorkspace(ctx context.Context, id string) (context.Context, error) {
	ctx, err := h.channelSettingsContext(ctx, id)
	if err != nil {
		return ctx, err
	}
	scope := sqlc.TelegramManagedWorkspaceParams{UserID: accountID(ctx), BotID: id}
	epoch, err := sqlc.New(h.AccountDB).TelegramManagedWorkspace(ctx, scope)
	if err != nil {
		return ctx, err
	}
	return db.WithChannelApprovalAuthority(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		current, err := q.TelegramManagedWorkspace(ctx, scope)
		if err == nil && current != epoch {
			return db.ErrBotMissing
		}
		return err
	}), nil
}

func (h *accountHandler) BeginTelegramManagedSetup(ctx context.Context, req api.BeginTelegramManagedSetupRequestObject) (api.BeginTelegramManagedSetupResponseObject, error) {
	ctx, err := h.telegramManagerWorkspace(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	setup, err := h.Telegram.BeginManaged(ctx, accountID(ctx), req.BotId)
	if err != nil {
		return nil, err
	}
	return api.BeginTelegramManagedSetup200JSONResponse(setup), nil
}

func (h *accountHandler) GetTelegramManagedSetup(ctx context.Context, req api.GetTelegramManagedSetupRequestObject) (api.GetTelegramManagedSetupResponseObject, error) {
	ctx, err := h.telegramManagerWorkspace(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	setup, err := h.Telegram.GetManaged(ctx, req.BotId, req.SetupId)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, bot.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return api.GetTelegramManagedSetup200JSONResponse(setup), nil
}

func (h *accountHandler) CancelTelegramManagedSetup(ctx context.Context, req api.CancelTelegramManagedSetupRequestObject) (api.CancelTelegramManagedSetupResponseObject, error) {
	ctx, err := h.telegramManagerWorkspace(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	if err := h.Telegram.CancelManaged(ctx, req.BotId, req.SetupId); err != nil {
		return nil, err
	}
	return api.CancelTelegramManagedSetup200JSONResponse(ok), nil
}
