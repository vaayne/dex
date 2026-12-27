package account

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

// PinTaskDelivery saves the model and grants for one delivery generation.
func PinTaskDelivery(ctx context.Context, q *sqlc.Queries, delivery sqlc.Session) (string, error) {
	runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: delivery.UserID, BotID: delivery.BotID})
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDenied
	}
	if err != nil {
		return "", err
	}
	main, err := q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{UserID: delivery.UserID, BotID: delivery.BotID, ChannelKey: "main"})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	model := engine.ModelRef{Provider: main.ModelProvider, ModelID: main.ModelID}
	if model == (engine.ModelRef{}) {
		bot, err := q.GetBot(ctx, delivery.BotID)
		if err != nil {
			return "", err
		}
		if bot.OwnerID != delivery.UserID {
			return "", ErrDenied
		}
		model = engine.ModelRef{Provider: bot.ModelProvider, ModelID: bot.ModelID}
	}
	return pinChatAuthorization(ctx, q, delivery.UserID, delivery.BotID, runtime, model, runnerGrant{})
}

// CheckTaskDelivery checks the original grant at the account receipt boundary.
// A replacement grant cannot authorize a receipt from an older generation.
func CheckTaskDelivery(ctx context.Context, q *sqlc.Queries, delivery sqlc.Session, requestID string) (string, error) {
	grant, err := q.TaskDeliveryGrant(ctx, sqlc.TaskDeliveryGrantParams{UserID: delivery.UserID, SourceID: requestID})
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDenied
	}
	if err != nil {
		return "", err
	}
	runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: delivery.UserID, BotID: delivery.BotID})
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
	primary := providerTransport{q: q, user: delivery.UserID, runtimeID: runtime, model: auth.Primary.Model, grant: auth.Primary.Version}
	if _, err := primary.authorize(ctx); err != nil {
		return "", err
	}
	return grant, nil
}

// TaskToolSource resolves a Task tool's calling account from its native input.
func TaskToolSource(ctx context.Context, q *sqlc.Queries, call engine.TaskContext) (sqlc.Session, sqlc.Submission, error) {
	conv, err := q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
		RuntimeID: call.BotID, ExecutionID: sql.NullInt64{Int64: call.ConversationID, Valid: true},
	})
	if err != nil {
		return conv, sqlc.Submission{}, err
	}
	if conv.AbortPending != 0 {
		return conv, sqlc.Submission{}, ErrDenied
	}
	if err := authorizeChatModel(ctx, q, conv.UserID, call.BotID, call.AccountModel, call.AccountGrant); err != nil {
		return conv, sqlc.Submission{}, err
	}
	if call.AccountOrigin == "web" && call.AccountSource == "dex:"+call.BotID+"/"+conv.ChannelKey {
		personal, err := q.IsPersonalAccountSession(ctx, sqlc.IsPersonalAccountSessionParams{SessionID: conv.ID, UserID: conv.UserID})
		if err != nil || !personal {
			return conv, sqlc.Submission{}, cmp.Or(err, ErrDenied)
		}
		return conv, sqlc.Submission{ID: call.SourceRequestID, SessionID: conv.ID, UserID: conv.UserID, Source: db.SourceUser, Origin: "web", Status: "pending"}, nil
	}
	src, err := q.GetSubmission(ctx, call.SourceRequestID)
	if err != nil {
		return conv, src, err
	}
	if src.Source != db.SourceTask || src.SessionID != conv.ID || src.UserID != conv.UserID {
		return conv, src, ErrDenied
	}
	grant, err := CheckTaskDelivery(ctx, q, conv, src.ID)
	if err == nil && grant != call.AccountGrant {
		err = ErrDenied
	}
	return conv, src, err
}

// SubmitTaskDelivery opens the member's native conversation for this Task wake.
func (c *Chat) SubmitTaskDelivery(ctx context.Context, delivery sqlc.Session, input engine.Input) (*engine.Submission, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if delivery.UserID != c.user {
		return nil, ErrDenied
	}
	grant, err := CheckTaskDelivery(ctx, c.q, delivery, input.RequestID)
	if err != nil {
		return nil, err
	}
	return c.submitAccountInput(ctx, delivery, input, grant)
}

func (c *Chat) submitAccountInput(ctx context.Context, delivery sqlc.Session, input engine.Input, grant string) (*engine.Submission, error) {
	var auth chatAuthorization
	if err := json.Unmarshal([]byte(grant), &auth); err != nil {
		return nil, ErrDenied
	}
	runtime, err := c.q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: c.user, BotID: delivery.BotID})
	if err != nil {
		return nil, err
	}
	bot, err := c.q.GetBot(ctx, delivery.BotID)
	if err != nil {
		return nil, err
	}
	if err := c.configureProviders(ctx); err != nil {
		return nil, err
	}
	ref, err := c.conversation(ctx, runtime, delivery)
	if err != nil {
		return nil, err
	}
	input.Model = auth.Primary.Model
	if input.Instructions == "" {
		input.Instructions = strings.TrimSpace(bot.Instructions + "\n" + bot.WorkInstructions)
	}
	input.ChatGrant = grant
	return c.bots.Submit(ctx, ref, input)
}

// StopTaskDelivery cancels a Task conversation in the member's workspace.
func (c *Chat) StopTaskDelivery(ctx context.Context, delivery sqlc.Session) error {
	if delivery.UserID != c.user || !delivery.ExecutionID.Valid {
		return ErrDenied
	}
	// A disabled user still has a native run to stop.
	runtime, err := c.q.StoredTaskRuntime(ctx, sqlc.StoredTaskRuntimeParams{UserID: c.user, BotID: delivery.BotID})
	if err != nil {
		return err
	}
	return c.bots.StopSession(ctx, engine.Ref{BotID: runtime, ID: delivery.ExecutionID.Int64})
}
