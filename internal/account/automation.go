package account

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

// PinAutomation pins the model from the target Session or the owner's own Main settings.
func PinAutomation(ctx context.Context, q *sqlc.Queries, a sqlc.Automation, target sqlc.Session) (string, error) {
	conv := sqlc.Session{UserID: a.UserID, BotID: a.BotID}
	model := engine.ModelRef{Provider: target.ModelProvider, ModelID: target.ModelID}
	if model == (engine.ModelRef{}) {
		return PinTaskDelivery(ctx, q, conv)
	}
	runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: a.UserID, BotID: a.BotID})
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDenied
	}
	if err != nil {
		return "", err
	}
	return pinChatAuthorization(ctx, q, a.UserID, a.BotID, runtime, model, runnerGrant{})
}

// CheckAutomationRun rejects a run with a missing, withdrawn or replaced grant.
func CheckAutomationRun(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, id string) (string, error) {
	grant, err := q.AccountAutomationRunGrant(ctx, sqlc.AccountAutomationRunGrantParams{
		ID: id, SessionID: conv.ID, UserID: conv.UserID, BotID: conv.BotID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDenied
	}
	if err != nil {
		return "", err
	}
	runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: conv.UserID, BotID: conv.BotID})
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDenied
	}
	if err != nil {
		return "", err
	}
	var auth chatAuthorization
	if err := json.Unmarshal([]byte(grant), &auth); err != nil {
		return "", ErrDenied
	}
	return grant, authorizeChatModel(ctx, q, conv.UserID, runtime, auth.Primary.Model, grant)
}

// SubmitBackground opens an authorized input in the account's private Bot workspace.
func (c *Chat) SubmitBackground(ctx context.Context, conv sqlc.Session, input engine.Input, grant string) (*engine.Submission, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if conv.UserID != c.user {
		return nil, ErrDenied
	}
	return c.submitAccountInput(ctx, conv, input, grant)
}

func (c *Chat) reportAutomation(ctx context.Context, call engine.TaskContext, report session.CheckReport) error {
	return c.writeControl(ctx, func(q *sqlc.Queries) error {
		conv, err := q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
			RuntimeID: call.BotID, ExecutionID: sql.NullInt64{Int64: call.ConversationID, Valid: true},
		})
		if err != nil {
			return err
		}
		if conv.UserID != c.user || conv.AbortPending != 0 || call.AccountOrigin != "automation" ||
			call.AccountSource != "dex:"+conv.BotID+"/automation" {
			return ErrDenied
		}
		grant, err := CheckAutomationRun(ctx, q, conv, call.SourceRequestID)
		if err != nil {
			return err
		}
		if grant != call.AccountGrant {
			return ErrDenied
		}
		if err := authorizeChatModel(ctx, q, c.user, call.BotID, call.AccountModel, grant); err != nil {
			return err
		}
		return session.StoreAutomationReport(ctx, q, call.SourceRequestID, report)
	})
}
