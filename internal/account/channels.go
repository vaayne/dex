package account

import (
	"context"
	"database/sql"

	"github.com/vaayne/dex/internal/channel/pairing"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

func (c *Chat) accountChannelTools(channels *pairing.Service) pairing.ChannelTools {
	caller := func(ctx context.Context, call engine.TaskContext, bot string) (sqlc.Session, string, string, error) {
		conv, err := c.q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
			RuntimeID: call.BotID, ExecutionID: sql.NullInt64{Int64: call.ConversationID, Valid: true},
		})
		if err != nil || conv.UserID != c.user || conv.AbortPending != 0 || conv.ParentID.Valid {
			return sqlc.Session{}, "", "", ErrDenied
		}
		targetBot, targetRuntime := conv.BotID, call.BotID
		if bot != "" && bot != conv.BotID {
			if _, err := accountAdminEpoch(ctx, c.q, c.user); err != nil {
				return sqlc.Session{}, "", "", ErrDenied
			}
			rt, err := c.q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: c.user, BotID: bot})
			if err != nil {
				return sqlc.Session{}, "", "", ErrDenied
			}
			targetBot, targetRuntime = bot, rt
		}
		if err := authorizeChatModel(ctx, c.q, c.user, call.BotID, call.AccountModel, call.AccountGrant); err != nil {
			return sqlc.Session{}, "", "", err
		}
		switch {
		case call.AccountOrigin == "web" && call.AccountSource == "dex:"+call.BotID+"/"+conv.ChannelKey:
		case call.AccountSource == "dex:"+conv.BotID+"/channel":
			receipt, err := c.q.AccountChannelInput(ctx, sqlc.AccountChannelInputParams{
				ID: call.SourceRequestID, SessionID: conv.ID, UserID: c.user,
			})
			if err != nil || receipt.RuntimeID != call.BotID {
				return sqlc.Session{}, "", "", ErrDenied
			}
		default:
			return sqlc.Session{}, "", "", ErrDenied
		}
		return conv, targetBot, targetRuntime, nil
	}
	return pairing.ChannelTools{
		AccountScoped: true,
		Read: func(ctx context.Context, call engine.TaskContext, view, bot string) (any, error) {
			_, targetBot, targetRuntime, err := caller(ctx, call, bot)
			if err != nil {
				return nil, err
			}
			if view == "channel_notification_targets" {
				return channels.WorkspaceNotificationTargets(ctx, targetBot, targetRuntime)
			}
			state, err := channels.Channels(ctx, targetRuntime)
			if err != nil {
				return nil, err
			}
			if view == "channel_pairing" {
				return map[string]bool{"telegram": len(state.Telegram.AllowedUsers) != 0, "feishu": state.Feishu.Paired, "wechat": state.Wechat.Enabled}, nil
			}
			return map[string]string{"telegram": state.Telegram.Status.State, "feishu": state.Feishu.Status, "wechat": state.Wechat.Status.State}, nil
		},
		Request: func(ctx context.Context, call engine.TaskContext, bot, operation, target string) (any, error) {
			conv, targetBot, targetRuntime, err := caller(ctx, call, bot)
			if err != nil {
				return nil, err
			}
			check := func(ctx context.Context, q *sqlc.Queries) error {
				s, err := q.GetSession(ctx, conv.ID)
				if err != nil || s.UserID != c.user || s.BotID != conv.BotID || s.AbortPending != 0 || s.ParentID.Valid {
					return ErrDenied
				}
				dreaming, err := session.InDream(ctx, q, s)
				if err != nil {
					return err
				}
				if dreaming {
					return ErrDenied
				}
				return authorizeChatModel(ctx, q, c.user, call.BotID, call.AccountModel, call.AccountGrant)
			}
			return channels.AccountChannelChange(ctx, c.user, conv.BotID, targetRuntime, targetBot, conv.ID, check, operation, target)
		},
	}
}
