package server

import (
	"context"
	"database/sql"
	"errors"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/channel/pairing"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func (h *accountHandler) channelWorkspace(ctx context.Context, botID string) (string, error) {
	q := sqlc.New(h.AccountDB)
	runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: accountID(ctx), BotID: botID})
	if errors.Is(err, sql.ErrNoRows) {
		return "", bot.ErrNotFound
	}
	return runtime, err
}

func (h *accountHandler) GetChannels(ctx context.Context, req api.GetChannelsRequestObject) (api.GetChannelsResponseObject, error) {
	runtime, err := h.channelWorkspace(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	channels, err := h.Pairing.Channels(ctx, runtime)
	if err != nil {
		return nil, err
	}
	return api.GetChannels200JSONResponse(channels), nil
}

func (h *accountHandler) GetFeishu(ctx context.Context, req api.GetFeishuRequestObject) (api.GetFeishuResponseObject, error) {
	runtime, err := h.channelWorkspace(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	view, err := h.Feishu.View(ctx, runtime)
	if err != nil {
		return nil, err
	}
	return api.GetFeishu200JSONResponse(view), nil
}

func (h *accountHandler) GetNotificationTargets(ctx context.Context, req api.GetNotificationTargetsRequestObject) (api.GetNotificationTargetsResponseObject, error) {
	runtime, err := h.channelWorkspace(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	if runtime != req.BotId {
		// Personal channel setup is required to create destinations in this workspace.
		return api.GetNotificationTargets200JSONResponse{Targets: []pairing.NotificationTarget{}}, nil
	}
	targets, err := h.Pairing.NotificationTargets(ctx, runtime)
	if err != nil {
		return nil, err
	}
	return api.GetNotificationTargets200JSONResponse(targets), nil
}

func (h *accountHandler) SetPrimaryNotificationTarget(ctx context.Context, req api.SetPrimaryNotificationTargetRequestObject) (api.SetPrimaryNotificationTargetResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	targetID := req.Body.TargetId
	err := db.WriteActiveChannel(ctx, h.AccountDB, req.BotId, func(q *sqlc.Queries) error {
		runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: accountID(ctx), BotID: req.BotId})
		if err != nil {
			return err
		}
		if runtime != req.BotId {
			// A shared Bot's default belongs to its owner.
			if targetID != "" {
				return bot.ErrNotFound
			}
			return nil
		}
		if targetID != "" {
			if _, err := q.GetConfiguredChannelAddress(ctx, sqlc.GetConfiguredChannelAddressParams{ID: targetID, BotID: runtime}); err != nil {
				return err
			}
		}
		_, err = q.SetPrimaryNotificationTarget(ctx, sqlc.SetPrimaryNotificationTargetParams{
			ID: runtime, PrimaryNotificationTarget: sql.NullString{String: targetID, Valid: targetID != ""},
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return api.SetPrimaryNotificationTarget200JSONResponse(ok), nil
}
