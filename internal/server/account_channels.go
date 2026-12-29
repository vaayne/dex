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
	if requester(ctx).role != "admin" {
		channels.Telegram.ManagerConfigured = false
		channels.Telegram.Status.Reason = ""
	}
	if requester(ctx).role != "admin" || runtime != req.BotId {
		channels.Telegram.ManagedCreationAvailable = false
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
	targets, err := h.Pairing.WorkspaceNotificationTargets(ctx, req.BotId, runtime)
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
		if targetID != "" {
			if _, err := q.GetConfiguredChannelAddress(ctx, sqlc.GetConfiguredChannelAddressParams{ID: targetID, BotID: runtime}); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					bots, listErr := q.VisibleBots(ctx, accountID(ctx))
					if listErr == nil {
						for _, b := range bots {
							otherRuntime, wsErr := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: accountID(ctx), BotID: b.ID})
							if wsErr != nil || otherRuntime == runtime {
								continue
							}
							if _, foundErr := q.GetConfiguredChannelAddress(ctx, sqlc.GetConfiguredChannelAddressParams{ID: targetID, BotID: otherRuntime}); foundErr == nil {
								return pairing.ErrNotificationTargetUnavailable
							}
						}
					}
					return sql.ErrNoRows
				}
				return err
			}
		}
		primary := sql.NullString{String: targetID, Valid: targetID != ""}
		if runtime != req.BotId {
			return q.SetWorkspaceNotificationTarget(ctx, sqlc.SetWorkspaceNotificationTargetParams{
				RuntimeID: runtime, PrimaryNotificationTarget: primary,
			})
		}
		_, err = q.SetPrimaryNotificationTarget(ctx, sqlc.SetPrimaryNotificationTargetParams{
			ID: runtime, PrimaryNotificationTarget: primary,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return api.SetPrimaryNotificationTarget200JSONResponse(ok), nil
}

// channelSettingsContext scopes one platform operation to the signed-in workspace.
func (h *accountHandler) channelSettingsContext(ctx context.Context, bot string) (context.Context, error) {
	runtime, err := h.channelWorkspace(ctx, bot)
	if err != nil {
		return ctx, err
	}
	ctx, err = db.WithChannelWorkspace(ctx, sqlc.New(h.AccountDB), accountID(ctx), runtime)
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, botKey{}, runtime), nil
}

func (h *accountHandler) SetTelegram(ctx context.Context, req api.SetTelegramRequestObject) (api.SetTelegramResponseObject, error) {
	ctx, err := h.channelSettingsContext(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	return h.handler.SetTelegram(ctx, req)
}

func (h *accountHandler) DeleteTelegram(ctx context.Context, req api.DeleteTelegramRequestObject) (api.DeleteTelegramResponseObject, error) {
	ctx, err := h.channelSettingsContext(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	return h.handler.DeleteTelegram(ctx, req)
}

func (h *accountHandler) CreateTelegramPairing(ctx context.Context, req api.CreateTelegramPairingRequestObject) (api.CreateTelegramPairingResponseObject, error) {
	ctx, err := h.channelSettingsContext(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	return h.handler.CreateTelegramPairing(ctx, req)
}

func (h *accountHandler) SetFeishu(ctx context.Context, req api.SetFeishuRequestObject) (api.SetFeishuResponseObject, error) {
	ctx, err := h.channelSettingsContext(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	return h.handler.SetFeishu(ctx, req)
}

func (h *accountHandler) DeleteFeishu(ctx context.Context, req api.DeleteFeishuRequestObject) (api.DeleteFeishuResponseObject, error) {
	ctx, err := h.channelSettingsContext(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	return h.handler.DeleteFeishu(ctx, req)
}

func (h *accountHandler) BeginFeishu(ctx context.Context, req api.BeginFeishuRequestObject) (api.BeginFeishuResponseObject, error) {
	ctx, err := h.channelSettingsContext(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	return h.handler.BeginFeishu(ctx, req)
}

func (h *accountHandler) PollFeishu(ctx context.Context, req api.PollFeishuRequestObject) (api.PollFeishuResponseObject, error) {
	ctx, err := h.channelSettingsContext(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	return h.handler.PollFeishu(ctx, req)
}

func (h *accountHandler) BeginWechatLogin(ctx context.Context, req api.BeginWechatLoginRequestObject) (api.BeginWechatLoginResponseObject, error) {
	ctx, err := h.channelSettingsContext(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	return h.handler.BeginWechatLogin(ctx, req)
}

func (h *accountHandler) PollWechatLogin(ctx context.Context, req api.PollWechatLoginRequestObject) (api.PollWechatLoginResponseObject, error) {
	ctx, err := h.channelSettingsContext(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	return h.handler.PollWechatLogin(ctx, req)
}

func (h *accountHandler) DeleteWechat(ctx context.Context, req api.DeleteWechatRequestObject) (api.DeleteWechatResponseObject, error) {
	ctx, err := h.channelSettingsContext(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	return h.handler.DeleteWechat(ctx, req)
}
