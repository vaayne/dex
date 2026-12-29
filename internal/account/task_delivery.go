package account

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strconv"
	"strings"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/task"
)

const noModelDeliveryGrant = `{"noModel":true}`

// PinTaskDelivery saves the model and grants for one delivery generation.
func PinTaskDelivery(ctx context.Context, q *sqlc.Queries, delivery sqlc.Session) (string, error) {
	runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: delivery.UserID, BotID: delivery.BotID})
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDenied
	}
	if err != nil {
		return "", err
	}
	bot, err := q.GetBot(ctx, delivery.BotID)
	if err != nil {
		return "", err
	}
	model := engine.ModelRef{Provider: delivery.ModelProvider, ModelID: delivery.ModelID}
	if model == (engine.ModelRef{}) {
		if bot.OwnerID == delivery.UserID {
			model = engine.ModelRef{Provider: bot.ModelProvider, ModelID: bot.ModelID}
			if model == (engine.ModelRef{}) && delivery.ID != 0 {
				return noModelDeliveryGrant, nil
			}
		} else {
			main, err := q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{UserID: delivery.UserID, BotID: delivery.BotID, ChannelKey: "main"})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return "", err
			}
			model = engine.ModelRef{Provider: main.ModelProvider, ModelID: main.ModelID}
		}
	}
	var binding runnerGrant
	if delivery.ID != 0 {
		binding, err = sessionRunnerGrant(ctx, q, delivery)
		if err != nil {
			return "", err
		}
	}
	if binding.ID == "" {
		binding, err = defaultHostRunnerFor(ctx, q, delivery.UserID, delivery)
		if err != nil {
			return "", err
		}
	}
	if p, pErr := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: delivery.UserID, ID: model.Provider}); pErr == nil && p.Api == "oar" {
		return pinTaskCLIAuthorization(ctx, q, delivery, runtime, p, model, binding)
	}
	return pinChatAuthorization(ctx, q, delivery.UserID, delivery.BotID, runtime, model, binding)
}

func pinTaskCLIAuthorization(ctx context.Context, q *sqlc.Queries, delivery sqlc.Session, runtime string, p sqlc.Provider, model engine.ModelRef, binding runnerGrant) (string, error) {
	cliRunner := cmp.Or(p.RunnerID, runner.LocalID)
	var cliGrant runnerGrant
	if binding.ID == cliRunner {
		cliGrant = binding
	} else {
		epoch, err := accountAdminEpoch(ctx, q, delivery.UserID)
		if err != nil {
			return "", ErrDenied
		}
		if cliRunner == runner.LocalID {
			cliGrant = runnerGrant{ID: runner.LocalID, HostEpoch: strconv.FormatInt(epoch, 10)}
		} else {
			enrollment, err := runner.PersonalEnrollment(ctx, q, delivery.UserID, cliRunner)
			if err != nil {
				return "", cliScopeError(err)
			}
			cliGrant = runnerGrant{ID: cliRunner, Enrollment: enrollment}
		}
	}
	cwd := delivery.Cwd
	if cwd == "" {
		if b, bErr := q.GetBot(ctx, delivery.BotID); bErr == nil {
			cwd = b.Cwd
		}
	}
	if cwd == "" && binding.ID != "" && binding.ID != runner.LocalID && binding.Enrollment != "" {
		if ws, wErr := q.AccountRunnerWorkspace(ctx, workspaceKey(delivery, binding)); wErr == nil {
			cwd = ws
		}
	}
	access, err := q.AccountBotAccess(ctx, sqlc.AccountBotAccessParams{UserID: delivery.UserID, RuntimeID: runtime})
	if err != nil {
		return "", cliScopeError(err)
	}
	auth := cliAuthorization{Model: model, ProviderVersion: p.CreatedAt, BotVersion: access, Runner: binding, CLIRunner: cliGrant, Cwd: cwd}
	if _, err := auth.provider(ctx, q, delivery.UserID, runtime); err != nil {
		return "", err
	}
	receipt, err := json.Marshal(chatAuthorization{CLI: &auth})
	return string(receipt), err
}

// CheckTaskDelivery checks the original grant at the account receipt boundary.
// A replacement grant cannot authorize a receipt from an older generation.
func CheckTaskDelivery(ctx context.Context, q *sqlc.Queries, delivery sqlc.Session, requestID string) (string, error) {
	runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: delivery.UserID, BotID: delivery.BotID})
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDenied
	}
	if err != nil {
		return "", err
	}
	attention := strings.HasPrefix(requestID, task.AttentionWakeRootPrefix)
	var grant string
	if attention {
		if delivery.ChannelKey != "main" || delivery.ParentID.Valid {
			return "", ErrDenied
		}
		grant, err = taskAttentionGrant(ctx, q, delivery.UserID, runtime, requestID)
	} else {
		grant, err = q.TaskDeliveryGrant(ctx, sqlc.TaskDeliveryGrantParams{UserID: delivery.UserID, SourceID: requestID})
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDenied
	}
	if err != nil {
		return "", err
	}
	if grant == noModelDeliveryGrant {
		if attention {
			return PinTaskDelivery(ctx, q, delivery)
		}
		if bot, bErr := q.GetBot(ctx, delivery.BotID); bErr == nil && bot.OwnerID == delivery.UserID && bot.ModelID == "" {
			return "", engine.ErrNoModel
		}
		return "", ErrDenied
	}
	var auth chatAuthorization
	if err := json.Unmarshal([]byte(grant), &auth); err != nil {
		return "", ErrDenied
	}
	if auth.CLI != nil {
		if _, err := auth.CLI.provider(ctx, q, delivery.UserID, runtime); err != nil {
			return "", err
		}
	} else {
		primary := providerTransport{q: q, user: delivery.UserID, runtimeID: runtime, model: auth.Primary.Model, grant: auth.Primary.Version}
		if _, err := primary.authorize(ctx); err != nil {
			return "", err
		}
	}
	if attention {
		if delivery.ModelProvider != "" || delivery.ModelID != "" {
			if mainGrant, mErr := PinTaskDelivery(ctx, q, delivery); mErr == nil && mainGrant != noModelDeliveryGrant {
				var mainAuth chatAuthorization
				if json.Unmarshal([]byte(mainGrant), &mainAuth) == nil {
					auth = mainAuth
				}
			}
		}
		auth.TaskAttention = requestID
		encoded, err := json.Marshal(auth)
		return string(encoded), err
	}
	return grant, nil
}

func taskAttentionGrant(ctx context.Context, q *sqlc.Queries, user, runtime, id string) (string, error) {
	suffix, ok := strings.CutPrefix(id, task.AttentionWakeRootPrefix)
	taskID, remaining, taskOK := strings.Cut(suffix, ":")
	generation, _, generationOK := strings.Cut(remaining, ":")
	number, err := strconv.ParseInt(generation, 10, 64)
	if !ok || !taskOK || !generationOK || err != nil {
		return "", ErrDenied
	}
	return q.AccountTaskAttentionGrant(ctx, sqlc.AccountTaskAttentionGrantParams{
		ID: id, TaskID: taskID, Generation: number, UserID: user, RuntimeID: runtime,
	})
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
	if call.AccountOrigin == "web" && isWebSource(call.BotID, conv, call.AccountSource) {
		key := session.AccountWebReceiptID(conv.UserID, conv.ID, call.SourceRequestID)
		web, err := q.AccountWebInput(ctx, sqlc.AccountWebInputParams{ID: key, SessionID: conv.ID, UserID: conv.UserID})
		if err == nil {
			var pinned session.AccountWebGrant
			if err := json.Unmarshal([]byte(web.Grant), &pinned); err != nil || pinned.Grant != call.AccountGrant {
				return conv, sqlc.Submission{}, ErrDenied
			}
			if err := CheckWeb(ctx, q, conv, key, pinned); err != nil {
				return conv, sqlc.Submission{}, err
			}
			src, err := q.GetSubmission(ctx, key)
			if err == nil && (src.Status != "pending" || src.StopRequested != 0) {
				err = ErrDenied
			}
			return conv, src, err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return conv, sqlc.Submission{}, err
		}
		if _, subErr := q.GetSubmission(ctx, call.SourceRequestID); errors.Is(subErr, sql.ErrNoRows) {
			personal, err := q.IsPersonalAccountSession(ctx, sqlc.IsPersonalAccountSessionParams{SessionID: conv.ID, UserID: conv.UserID})
			if err != nil || !personal {
				return conv, sqlc.Submission{}, cmp.Or(err, ErrDenied)
			}
			return conv, sqlc.Submission{ID: call.SourceRequestID, SessionID: conv.ID, UserID: conv.UserID, Source: db.SourceUser, Origin: "web", Status: "pending"}, nil
		}
	}
	src, err := q.GetSubmission(ctx, call.SourceRequestID)
	if err != nil {
		return conv, src, err
	}
	if src.SessionID != conv.ID || src.UserID != conv.UserID {
		return conv, src, ErrDenied
	}
	attention := src.Source == db.SourceWake && strings.HasPrefix(src.ID, task.AttentionWakeRootPrefix)
	switch {
	case src.Source == db.SourceTask || attention:
		grant, err := CheckTaskDelivery(ctx, q, conv, src.ID)
		if err == nil && grant != call.AccountGrant {
			err = ErrDenied
		}
		return conv, src, err
	case src.Source == db.SourceAutomation:
		grant, err := CheckAutomationRun(ctx, q, conv, src.ID)
		if err == nil && grant != call.AccountGrant {
			err = ErrDenied
		}
		return conv, src, err
	case src.Source == db.SourceEvent:
		if src.Status != "pending" || src.StopRequested != 0 {
			return conv, src, ErrDenied
		}
		return conv, src, CheckEventGrant(ctx, q, conv.UserID, conv.BotID, call.AccountGrant)
	case src.Source == db.SourceParent, src.Source == db.SourceChild, src.Source == db.SourceUser, src.Source == db.SourceWake:
		if src.Status != "pending" || src.StopRequested != 0 || src.ChannelRevoked != 0 {
			return conv, src, ErrDenied
		}
		return conv, src, CheckSession(ctx, q, conv)
	default:
		return conv, src, ErrDenied
	}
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
	if input.WhenBusy == "steer" {
		if fresh, fErr := PinTaskDelivery(ctx, c.q, delivery); fErr == nil && fresh != "" {
			grant = fresh
		}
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
	if auth.CLI != nil {
		input.Model = auth.CLI.Model
		input.CLI = true
		input.RunnerID = auth.CLI.Runner.ID
		input.CLIRunnerID = auth.CLI.cliRunner().ID
		input.Cwd = auth.CLI.Cwd
		if input.Cwd == "" && auth.CLI.Runner.ID == runner.LocalID {
			if resolved, rErr := c.resolveLocalProject(ctx, runtime, delivery.Cwd); rErr == nil {
				input.Cwd = resolved
			}
		}
	} else {
		input.Model = auth.Primary.Model
		if _, adminErr := accountAdminEpoch(ctx, c.q, c.user); adminErr == nil {
			input.Cwd = delivery.Cwd
			input.RunnerID = delivery.RunnerID
			if input.RunnerID == "" && bot.OwnerID == c.user {
				input.RunnerID = bot.RunnerID
				if input.Cwd == "" {
					input.Cwd = bot.Cwd
				}
			}
		}
	}
	if input.ThinkingLevel == "" {
		if delivery.ModelProvider != "" || delivery.ModelID != "" {
			input.ThinkingLevel = delivery.ThinkingLevel
		} else if bot.OwnerID == c.user {
			input.ThinkingLevel = bot.ThinkingLevel
		}
	}
	input.TaskAttention = auth.TaskAttention != ""
	if !input.Child && !delivery.ParentID.Valid && delivery.ChannelKey != session.MainKey {
		input.ReportToMain = true
	}
	if input.Instructions == "" {
		input.Instructions = bot.Instructions
	}
	if input.CLI && input.ModelSuffix != session.ChannelReplySuffix {
		input.ModelSuffix = ""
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
