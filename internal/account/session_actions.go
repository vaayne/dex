package account

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/dream"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/task"
)

func (c *Chat) SubmitWeb(ctx context.Context, s sqlc.Session, input engine.Input) (*engine.Submission, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.user != s.UserID {
		return nil, ErrDenied
	}
	if input.Origin == "dream" {
		bot, err := c.q.GetBot(ctx, s.BotID)
		if err != nil {
			return nil, err
		}
		input.Instructions = dream.Instructions(s.BotID, bot.Instructions)
	} else {
		current, err := c.readSession(ctx, s.BotID, s.ID)
		if err != nil {
			return nil, err
		}
		s = current
	}
	runtime, err := c.q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: c.user, BotID: s.BotID})
	if err != nil {
		return nil, cliScopeError(err)
	}
	if err := c.configureProviders(ctx); err != nil {
		return nil, err
	}
	ref, err := c.conversation(ctx, runtime, s)
	if err != nil {
		return nil, err
	}
	input.Source = chatSource(runtime, s)
	if input.Origin == "dream" {
		input.Source = "dex:" + runtime + "/dream/" + input.RequestID
	} else if !input.Child && !s.ParentID.Valid && s.ChannelKey != session.MainKey {
		input.ReportToMain = true
	}
	if input.CLI && input.ModelSuffix != session.ChannelReplySuffix {
		input.ModelSuffix = ""
	}
	return c.bots.Submit(ctx, ref, input)
}

func (c *Chat) ContinueSession(ctx context.Context, bot string, id int64, request string, changed func()) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	ref, input, err := c.sessionAction(ctx, bot, id)
	if errors.Is(err, ErrDenied) {
		ref, input, err = c.deliveryContinueInput(ctx, bot, id, request)
	}
	if err != nil {
		return err
	}
	if input.CLI {
		return session.ErrCLIAction
	}
	if ref.ID == 0 {
		return session.ErrNothingToContinue
	}
	if err := c.configureProviders(ctx); err != nil {
		return err
	}
	input.Changed = changed
	_, err = c.bots.Continue(ctx, ref, request, input)
	return err
}

func (c *Chat) deliveryContinueInput(ctx context.Context, bot string, id int64, request string) (engine.Ref, engine.Input, error) {
	s, err := c.readSession(ctx, bot, id)
	if err != nil {
		return engine.Ref{}, engine.Input{}, err
	}
	key := session.AccountWebReceiptID(c.user, s.ID, request)
	var pinned session.AccountWebGrant
	var runtime string
	var isActiveDelivery bool
	err = c.writeControl(ctx, func(q *sqlc.Queries) error {
		delivery, active, tErr := task.ActiveDeliveryTask(ctx, q, s.ID)
		if tErr != nil {
			return tErr
		}
		isActiveDelivery = active && delivery.UserID == c.user && delivery.ResponsibleSessionID.Int64 == s.ID
		if !isActiveDelivery {
			// Retired Task delivery sessions may still be continued without restoring Task scope.
			if strings.HasPrefix(s.ChannelKey, "event:") || strings.HasPrefix(s.ChannelKey, "automation:") || strings.HasPrefix(s.ChannelKey, "dream:") {
				return ErrDenied
			}
			if hasTask, dErr := q.HasTaskSession(ctx, s.ID); dErr != nil || !hasTask {
				return ErrDenied
			}
		}
		var wErr error
		runtime, wErr = q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: c.user, BotID: s.BotID})
		if errors.Is(wErr, sql.ErrNoRows) {
			return ErrDenied
		}
		if wErr != nil {
			return wErr
		}
		if !isActiveDelivery {
			ref, input, err := resolveSessionInput(ctx, q, c.user, s)
			if err != nil {
				return err
			}
			input, err = c.pinSessionInput(ctx, q, s, ref, input)
			if err != nil {
				return err
			}
			pinned = session.AccountWebGrant{Options: input.Options, Grant: input.ChatGrant}
			return nil
		}
		if _, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ID: key, SessionID: s.ID, Content: "", Attachments: "null",
			Source: db.SourceUser, Origin: "web", WhenBusy: "followUp", CreatedAt: time.Now().UnixMilli(),
		}); err != nil {
			return err
		}
		if err := task.BindInput(ctx, q, key); err != nil {
			return err
		}
		pinned, err = c.PinWeb(ctx, q, s, key, true)
		if err != nil {
			return err
		}
		encoded, err := json.Marshal(pinned)
		if err != nil {
			return err
		}
		return q.SaveAccountWebInput(ctx, sqlc.SaveAccountWebInputParams{
			SubmissionID: key, RequestID: request, Grant: string(encoded),
		})
	})
	if err != nil {
		return engine.Ref{}, engine.Input{}, err
	}
	ref := engine.Ref{BotID: runtime, ID: s.ExecutionID.Int64}
	input := engine.Input{
		RequestID: request, Options: pinned.Options, Kind: "message", Origin: "web",
		Source: chatSource(runtime, s), ChatGrant: pinned.Grant, TaskDelivery: isActiveDelivery,
		BeforeAdmission: func(ctx context.Context) error {
			if !isActiveDelivery {
				return authorizeChatModel(ctx, c.q, c.user, runtime, pinned.Options.Model, pinned.Grant)
			}
			return CheckWeb(ctx, c.q, s, key, pinned)
		},
	}
	return ref, input, nil
}

func (c *Chat) CompactSession(ctx context.Context, bot string, id int64, keep, request string) error {
	return c.CompactSessionChecked(ctx, bot, id, keep, request, nil)
}

func (c *Chat) CompactSessionChecked(ctx context.Context, bot string, id int64, keep, request string, check func(context.Context) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	ref, input, err := c.sessionAction(ctx, bot, id)
	if err != nil {
		return err
	}
	if input.CLI {
		return session.ErrCLICompact
	}
	if ref.ID == 0 {
		return session.ErrNothingToCompact
	}
	if check != nil {
		prev := input.BeforeAdmission
		input.BeforeAdmission = func(ctx context.Context) error {
			if prev != nil {
				if err := prev(ctx); err != nil {
					return err
				}
			}
			return check(ctx)
		}
	}
	if err := c.configureProviders(ctx); err != nil {
		return err
	}
	if request == "" {
		request = uuid.NewV7().String()
	}
	err = c.bots.Compact(ctx, ref, keep, request, input)
	if errors.Is(err, engine.ErrInvalidInput) && strings.Contains(err.Error(), "compact request ID") {
		return session.ErrOperationID
	}
	return err
}

func (c *Chat) WithdrawExecutionInput(ctx context.Context, conv sqlc.Session, request string) (engine.Withdrawal, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !conv.ExecutionID.Valid {
		return engine.NotAdmitted, nil
	}
	runtime, err := c.q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: c.user, BotID: conv.BotID})
	if errors.Is(err, sql.ErrNoRows) {
		return engine.NotAdmitted, nil
	}
	if err != nil {
		return engine.NotAdmitted, err
	}
	return c.bots.Withdraw(ctx, engine.Ref{BotID: runtime, ID: conv.ExecutionID.Int64}, request)
}

func (c *Chat) ClearSession(ctx context.Context, bot string, id int64, request, handoff string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, err := c.readSession(ctx, bot, id)
	if err != nil {
		return err
	}
	ref, input, err := c.actionInput(ctx, c.q, s)
	if errors.Is(err, session.ErrNoModel) {
		ref, input, err = c.sessionInput(ctx, c.q, s)
		if err == nil {
			key := sqlc.AccountBotAccessParams{UserID: c.user, RuntimeID: ref.BotID}
			version, accessErr := c.q.AccountBotAccess(ctx, key)
			if accessErr != nil {
				return cliScopeError(accessErr)
			}
			input.BeforeAdmission = func(ctx context.Context) error {
				current, err := c.q.AccountBotAccess(ctx, key)
				if err != nil {
					return cliScopeError(err)
				}
				if current != version {
					return ErrDenied
				}
				return nil
			}
		}
	}
	if err != nil {
		return err
	}
	ref, err = c.conversation(ctx, ref.BotID, s)
	if err != nil {
		return err
	}
	err = c.bots.ResetChecked(ctx, ref, request, strings.TrimSpace(handoff), input.BeforeAdmission)
	if errors.Is(err, engine.ErrInvalidInput) {
		return session.ErrResetID
	}
	return err
}

func (c *Chat) WithdrawSessionInput(ctx context.Context, bot string, id int64, request string) (session.WithdrawnMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ref, input, err := c.sessionAction(ctx, bot, id)
	if err != nil {
		return session.WithdrawnMessage{}, err
	}
	if ref.ID == 0 {
		return session.WithdrawnMessage{}, sql.ErrNoRows
	}
	message, status, err := c.bots.WithdrawAccountInput(ctx, ref, request, input.BeforeAdmission)
	if err != nil {
		return session.WithdrawnMessage{}, err
	}
	if status == engine.Withdrawn {
		return session.WithdrawnMessage{ID: request, Content: message.Content, Attachments: message.Attachments}, nil
	}
	if status == engine.Placed {
		return session.WithdrawnMessage{}, session.ErrAlreadyStarted
	}
	return session.WithdrawnMessage{}, sql.ErrNoRows
}

type accountForkResult struct {
	EntryID  int64  `json:"entryId"`
	Before   bool   `json:"before"`
	RunnerID string `json:"runnerId,omitempty"`
	ForkID   int64  `json:"forkId"`
}

func (c *Chat) ForkSession(ctx context.Context, bot string, id, entry int64, before bool, request, runnerID string) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	source, err := c.readSession(ctx, bot, id)
	if err != nil {
		return 0, err
	}
	actionSource := source
	if strings.TrimSpace(runnerID) != "" {
		// Forking to a new Runner is the way out of a Session whose Runner was deleted.
		actionSource.RunnerID = ""
	}
	ref, input, err := c.actionInput(ctx, c.q, actionSource)
	if err != nil {
		return 0, err
	}
	botRow, err := c.q.GetBot(ctx, bot)
	if err != nil {
		return 0, err
	}
	from := cmp.Or(source.RunnerID, botRow.RunnerID, runner.LocalID)
	forkRunnerID, forkCwd := source.RunnerID, source.Cwd
	forkEnrollment, err := c.q.AccountSessionRunnerEnrollment(ctx, source.ID)
	if err != nil {
		return 0, err
	}
	selected := strings.TrimSpace(runnerID)
	if selected != "" {
		if strings.EqualFold(selected, runner.LocalID) {
			selected = runner.LocalID
		}
		forkRunnerID = selected
	}
	if request != "" {
		prior, err := c.q.GetOperation(ctx, sqlc.GetOperationParams{UserID: c.user, Key: request})
		if err == nil {
			var saved accountForkResult
			if prior.Action != "fork" || prior.SessionID != id || json.Unmarshal([]byte(prior.Result), &saved) != nil || saved.EntryID != entry || saved.Before != before || saved.RunnerID != forkRunnerID {
				return 0, session.ErrOperationID
			}
			target, err := c.readSession(ctx, bot, saved.ForkID)
			return target.ID, err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
	}
	if selected != "" {
		forkEnrollment = ""
		if selected == runner.LocalID {
			if _, err := accountAdminEpoch(ctx, c.q, c.user); err != nil {
				return 0, err
			}
		} else if _, found, err := registeredHostBinding(ctx, c.q, source, selected); found || err != nil {
			if err != nil {
				return 0, err
			}
		} else {
			enrollment, err := runner.PersonalEnrollment(ctx, c.q, c.user, selected)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					if _, rErr := c.q.GetRunner(ctx, selected); errors.Is(rErr, sql.ErrNoRows) {
						return 0, runner.ErrNotFound
					}
				}
				return 0, cliScopeError(err)
			}
			forkEnrollment = enrollment
		}
		if forkRunnerID != from {
			forkCwd = ""
		}
	}
	if ref.ID == 0 {
		return 0, engine.ErrItemNotFound
	}
	to := cmp.Or(forkRunnerID, botRow.RunnerID, runner.LocalID)
	runnerName := func(rid string) string {
		if rid == runner.LocalID {
			return rid
		}
		if row, err := c.q.GetRunner(ctx, rid); err == nil && row.Name != "" {
			return row.Name
		}
		return rid
	}
	move := func(ranIn string) (engine.Move, error) {
		ran := cmp.Or(ranIn, from)
		if ran == to {
			return engine.Move{}, nil
		}
		text := fmt.Sprintf("This session moved from `%s` to `%s`. Session history was kept. Files and background tasks were not moved. Check that the files you need exist before continuing.", runnerName(ran), runnerName(to))
		return engine.Move{From: ran, Text: text}, nil
	}
	forkRef, copied, err := c.bots.Fork(ctx, ref, entry, before, move)
	if err != nil {
		return 0, err
	}
	var target sqlc.Session
	err = c.writeControl(ctx, func(q *sqlc.Queries) error {
		if err := authorizeChatModel(ctx, q, c.user, ref.BotID, input.Model, input.ChatGrant); err != nil {
			return err
		}
		title := source.Title
		if source.ChannelKey == session.MainKey {
			title = "Main"
		}
		if title = strings.TrimSpace(title); title != "" {
			title += " (fork)"
		}
		var err error
		target, err = q.CreateRelatedSession(ctx, sqlc.CreateRelatedSessionParams{
			UserID: c.user, BotID: bot, ChannelKey: session.NewChannelKey(), Title: title,
			ModelProvider: input.Model.Provider, ModelID: input.Model.ModelID, ThinkingLevel: input.ThinkingLevel, Cwd: forkCwd, RunnerID: forkRunnerID, CreatedAt: time.Now().UnixMilli(),
			ForkedFrom: sql.NullInt64{Int64: id, Valid: true}, ExecutionID: sql.NullInt64{Int64: forkRef.ID, Valid: copied},
		})
		if err != nil {
			return err
		}
		if forkEnrollment != "" {
			if err := q.SaveAccountSessionRunnerEnrollment(ctx, sqlc.SaveAccountSessionRunnerEnrollmentParams{
				SessionID: target.ID, RunnerEnrollment: forkEnrollment,
			}); err != nil {
				return err
			}
		}
		if request == "" {
			return nil
		}
		result, err := json.Marshal(accountForkResult{EntryID: entry, Before: before, RunnerID: forkRunnerID, ForkID: target.ID})
		if err != nil {
			return err
		}
		wrote, err := q.CreateOperation(ctx, sqlc.CreateOperationParams{
			UserID: c.user, Key: request, BotID: bot, SessionID: id, Action: "fork", Result: string(result),
		})
		if err == nil && wrote == 0 {
			return session.ErrOperationID
		}
		return err
	})
	return target.ID, err
}

func (c *Chat) ForkExecution(ctx context.Context, conv sqlc.Session, entry int64, before bool, move func(string) (engine.Move, error)) (engine.Ref, bool, error) {
	if conv.UserID != c.user || !conv.ExecutionID.Valid {
		return engine.Ref{}, false, ErrDenied
	}
	runtime, err := c.q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: c.user, BotID: conv.BotID})
	if err != nil {
		return engine.Ref{}, false, cliScopeError(err)
	}
	return c.bots.Fork(ctx, engine.Ref{BotID: runtime, ID: conv.ExecutionID.Int64}, entry, before, move)
}

func (c *Chat) sessionAction(ctx context.Context, bot string, id int64) (engine.Ref, engine.Input, error) {
	s, err := c.readSession(ctx, bot, id)
	if err != nil {
		return engine.Ref{}, engine.Input{}, err
	}
	return c.actionInput(ctx, c.q, s)
}
