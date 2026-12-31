package server

import (
	"context"
	"database/sql"
	"errors"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
)

func (h *handler) SetTelegramManager(ctx context.Context, req api.SetTelegramManagerRequestObject) (api.SetTelegramManagerResponseObject, error) {
	if req.Body == nil || req.Body.Token == nil {
		return nil, errInvalid
	}
	if err := h.Telegram.SetManager(ctx, *req.Body.Token); err != nil {
		return nil, err
	}
	return api.SetTelegramManager200JSONResponse(ok), nil
}

func (h *handler) BeginTelegramManagedSetup(ctx context.Context, _ api.BeginTelegramManagedSetupRequestObject) (api.BeginTelegramManagedSetupResponseObject, error) {
	setup, err := h.Telegram.BeginManaged(ctx, channelAddress(ctx))
	if err != nil {
		return nil, err
	}
	return api.BeginTelegramManagedSetup200JSONResponse(setup), nil
}

func (h *handler) GetTelegramManagedSetup(ctx context.Context, req api.GetTelegramManagedSetupRequestObject) (api.GetTelegramManagedSetupResponseObject, error) {
	setup, err := h.Telegram.GetManaged(ctx, channelAddress(ctx), req.SetupId)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, bot.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return api.GetTelegramManagedSetup200JSONResponse(setup), nil
}

func (h *handler) CancelTelegramManagedSetup(ctx context.Context, req api.CancelTelegramManagedSetupRequestObject) (api.CancelTelegramManagedSetupResponseObject, error) {
	if err := h.Telegram.CancelManaged(ctx, channelAddress(ctx), req.SetupId); err != nil {
		return nil, err
	}
	return api.CancelTelegramManagedSetup200JSONResponse(ok), nil
}
