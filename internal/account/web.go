package account

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/task"
)

// PinLegacyMonitor restores execution for a stored Monitor from the original
// installation. The existing session and root receipt are checked by the dispatcher.
func PinLegacyMonitor(ctx context.Context, q *sqlc.Queries, conv sqlc.Session) (session.AccountWebGrant, error) {
	grant, err := PinTaskDelivery(ctx, q, conv)
	if err != nil {
		return session.AccountWebGrant{}, err
	}
	var pinned chatAuthorization
	if err := json.Unmarshal([]byte(grant), &pinned); err != nil {
		return session.AccountWebGrant{}, ErrDenied
	}
	bot, err := q.GetBot(ctx, conv.BotID)
	if err != nil {
		return session.AccountWebGrant{}, err
	}
	out := session.AccountWebGrant{Grant: grant}
	out.Options.Model = pinned.Primary.Model
	out.Options.Instructions = bot.Instructions
	return out, nil
}

func (c *Chat) SubmitSession(ctx context.Context, s sqlc.Session, input engine.Input) (*engine.Submission, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.user != s.UserID || s.AbortPending != 0 {
		return nil, ErrDenied
	}
	ref, resolved, err := resolveSessionInput(ctx, c.q, c.user, s)
	if err != nil {
		return nil, err
	}
	resolved, err = c.pinSessionInput(ctx, c.q, s, ref, resolved)
	if err != nil {
		return nil, err
	}
	if err := c.configureProviders(ctx); err != nil {
		return nil, err
	}
	convRef, err := c.conversation(ctx, ref.BotID, s)
	if err != nil {
		return nil, err
	}
	if !input.CLI && c.hostEnvs != nil {
		runnerID := s.RunnerID
		if runnerID == "" {
			if b, bErr := c.q.GetBot(ctx, s.BotID); bErr == nil {
				runnerID = b.RunnerID
			}
		}
		if runnerID != "" && runnerID != runner.LocalID {
			if row, rErr := c.q.GetRunner(ctx, runnerID); rErr == nil && row.Kind == string(runner.KindSSH) {
				handle, hErr := c.openHostHandle(ctx, s.BotID, runnerID)
				if hErr != nil {
					return nil, hErr
				}
				_ = handle.Close(context.WithoutCancel(ctx))
			}
		}
	}
	input.Options = resolved.Options
	if input.CLI && input.ModelSuffix != session.ChannelReplySuffix {
		input.ModelSuffix = ""
	}
	input.ChatGrant = resolved.ChatGrant
	input.ReportToMain = resolved.ReportToMain && !strings.HasPrefix(input.Origin, engine.IndependentRequestOrigin)
	return c.bots.Submit(ctx, convRef, input)
}

func CheckSession(ctx context.Context, q *sqlc.Queries, s sqlc.Session) error {
	if s.AbortPending != 0 {
		return ErrDenied
	}
	ref, input, err := resolveSessionInput(ctx, q, s.UserID, s)
	if err != nil {
		return err
	}
	if _, err := pinChatAuthorization(ctx, q, s.UserID, s.BotID, ref.BotID, input.Model, runnerGrant{}); err == nil {
		return nil
	} else if !errors.Is(err, ErrDenied) {
		return err
	}
	p, err := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: s.UserID, ID: input.Model.Provider})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	if p.Api != "oar" {
		return ErrDenied
	}
	return nil
}

func (c *Chat) PinWeb(ctx context.Context, q *sqlc.Queries, s sqlc.Session, id string, delivery bool) (session.AccountWebGrant, error) {
	if s.UserID != c.user || s.AbortPending != 0 {
		return session.AccountWebGrant{}, ErrDenied
	}
	if !delivery {
		ref, input, err := c.actionInput(ctx, q, s)
		if errors.Is(err, ErrDenied) && ref.BotID != "" && input.Model.ModelID == "" {
			bot, readErr := q.GetBot(ctx, s.BotID)
			if readErr != nil {
				return session.AccountWebGrant{}, readErr
			}
			if bot.OwnerID == c.user {
				return session.AccountWebGrant{}, engine.ErrNoModel
			}
		}
		if err == nil && ref.ID != 0 {
			if busyErr := c.bots.CheckWakeModelBusy(ctx, ref, input.Model); busyErr != nil && !errors.Is(busyErr, engine.ErrModelsPending) {
				return session.AccountWebGrant{}, busyErr
			}
		}
		return session.AccountWebGrant{Options: input.Options, Grant: input.ChatGrant}, err
	}
	if _, err := q.TaskDeliveryGrant(ctx, sqlc.TaskDeliveryGrantParams{UserID: s.UserID, SourceID: id}); err != nil {
		return session.AccountWebGrant{}, cliScopeError(err)
	}
	ref, input, err := resolveSessionInput(ctx, q, c.user, s)
	if err != nil {
		return session.AccountWebGrant{}, err
	}
	input, err = c.pinSessionInput(ctx, q, s, ref, input)
	if err != nil {
		return session.AccountWebGrant{}, err
	}
	bot, err := q.GetBot(ctx, s.BotID)
	if err != nil {
		return session.AccountWebGrant{}, err
	}
	input.Instructions = bot.Instructions
	return session.AccountWebGrant{Options: input.Options, Grant: input.ChatGrant, Task: true}, nil
}

func CheckWeb(ctx context.Context, q *sqlc.Queries, s sqlc.Session, id string, pinned session.AccountWebGrant) error {
	if pinned.DreamEpoch != nil {
		return checkDream(ctx, q, s, id, pinned)
	}
	current, err := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{UserID: s.UserID, BotID: s.BotID, SessionID: s.ID})
	if err != nil {
		return cliScopeError(err)
	}
	if current.AbortPending != 0 {
		return ErrDenied
	}
	if pinned.Task {
		delivery, active, err := task.ActiveDeliveryTask(ctx, q, current.ID)
		if err != nil {
			return err
		}
		if !active || delivery.UserID != current.UserID || delivery.ResponsibleSessionID.Int64 != current.ID {
			return ErrDenied
		}
		if _, err := q.TaskDeliveryGrant(ctx, sqlc.TaskDeliveryGrantParams{UserID: current.UserID, SourceID: id}); err != nil {
			return cliScopeError(err)
		}
	} else {
		personal, err := q.IsPersonalAccountSession(ctx, sqlc.IsPersonalAccountSessionParams{SessionID: current.ID, UserID: current.UserID})
		if err != nil {
			return err
		}
		if !personal {
			return ErrDenied
		}
	}
	runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: current.UserID, BotID: current.BotID})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	return authorizeChatModel(ctx, q, current.UserID, runtime, pinned.Options.Model, pinned.Grant)
}
