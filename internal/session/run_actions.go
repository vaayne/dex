package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

// ErrNothingToCompact means that the session has never run, so it has no context to compact.
var ErrNothingToCompact = errors.New("the session has no context to compact")

// ErrNothingToContinue means that the session has never run, so there is no run to continue.
var ErrNothingToContinue = errors.New("the session has no run to continue")

// Continue runs a writable session again on its current context, for example after a failed or
// stopped run. It sends no new message. A retry with the same request ID starts nothing new. It
// returns engine.ErrBusy while the session runs.
func (s *Service) Continue(ctx context.Context, botID string, sessionID int64, requestID string) error {
	if s.engine == nil && s.accountTasks != nil && s.accountTasks.Continue != nil {
		return s.continueAccount(ctx, botID, sessionID, requestID)
	}
	return s.runAction(ctx, botID, sessionID, requestID, nil, nil)
}

// Compact summarizes the older context of a writable session. It also works while the session runs; the
// summary joins the context at the run's next boundary. The transcript shows the progress and the
// outcome. Instructions say what the summary must keep.
func (s *Service) Compact(ctx context.Context, botID string, sessionID int64, instructions, requestID string) error {
	return s.compact(ctx, botID, sessionID, instructions, requestID, nil)
}

func (s *Service) compact(ctx context.Context, botID string, sessionID int64, instructions, requestID string, check controlCheck) error {
	conv, err := s.nonDreamSession(ctx, botID, sessionID)
	if err != nil {
		return err
	}
	if isolatedEventSession(conv.ChannelKey) {
		return eventScopeError()
	}
	if s.engine == nil && s.accountTasks != nil && s.accountTasks.Compact != nil {
		return s.compactAccount(ctx, botID, sessionID, instructions, requestID, check)
	}
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return err
	}
	options, err := s.admissionOptions(ctx, s.q, bot, conv)
	if err != nil {
		return err
	}
	if options.CLI {
		return s.compactCLI(ctx, botID, sessionID, instructions, requestID, check)
	}
	return s.runAction(ctx, botID, sessionID, requestID, &instructions, check)
}

func (s *Service) compactCLI(ctx context.Context, botID string, sessionID int64, instructions, requestID string, check controlCheck) error {
	unlock, err := s.lockSession(ctx, sessionID)
	if err != nil {
		return err
	}
	defer unlock()
	if s.leaseUntil.Load() != 0 {
		return engine.ErrMaintenance
	}
	conv, err := s.nonDreamSession(ctx, botID, sessionID)
	if err != nil {
		return err
	}
	if conv.AbortPending != 0 {
		return ErrSessionBusy
	}
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return err
	}
	options, err := s.admissionOptions(ctx, s.q, bot, conv)
	if err != nil {
		return err
	}
	if !options.CLI {
		return ErrSessionBusy
	}
	provider, err := s.q.GetProvider(ctx, options.Model.Provider)
	if err != nil {
		return ErrCLICompact
	}
	binding, err := s.q.GetCliBinding(ctx, conv.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNothingToCompact
	}
	if err != nil {
		return err
	}
	provider = s.cliBindingProvider(ctx, provider, binding)
	if !binding.ExternalID.Valid || binding.ExternalID.String == "" ||
		binding.ProviderID != provider.ID || binding.Command != provider.Command ||
		binding.Runtime != provider.Args || binding.RunnerID != cliRunnerID(provider) {
		return ErrNothingToCompact
	}
	if requestID != "" {
		receipt, err := s.q.GetOperation(ctx, sqlc.GetOperationParams{UserID: conv.UserID, Key: requestID})
		if err == nil {
			var prior compactResult
			if receipt.Action != "compact" || receipt.SessionID != sessionID ||
				json.Unmarshal([]byte(receipt.Result), &prior) != nil || prior.Instructions != instructions {
				return ErrOperationID
			}
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	cliBinding := engine.CLIBinding{
		Command:    provider.Command,
		Runtime:    provider.Args,
		RunnerID:   binding.RunnerID,
		HostKey:    binding.HostKey,
		Cwd:        binding.Cwd,
		ExternalID: binding.ExternalID.String,
	}
	ref := engine.Ref{BotID: botID}
	if conv.ExecutionID.Valid {
		ref.ID = conv.ExecutionID.Int64
	}
	if err := s.checkCompactControl(ctx, check); err != nil {
		return err
	}
	outcome, err := s.engine.CompactDexOAR(ctx, ref, cliBinding, provider.ID)
	if errors.Is(err, engine.ErrDexOARUnsupportedControl) {
		return ErrCLICompact
	}
	if err != nil {
		return err
	}
	if outcome.Kind != "completed" {
		if outcome.Kind == "rejected" && outcome.Code == "busy" {
			return engine.ErrBusy
		}
		return fmt.Errorf("OAR compaction %s: %s", outcome.Kind, cmp.Or(outcome.Reason, outcome.Code, "did not complete"))
	}
	if err := s.engine.RecordCLICompaction(ctx, ref, requestID); err != nil {
		slog.WarnContext(ctx, "record CLI compaction", "session", sessionID, "reason", err.Error())
	}
	s.writeMu.Lock()
	_, _ = s.q.SetCliUsage(ctx, sqlc.SetCliUsageParams{SessionID: conv.ID, UsageJson: ""})
	s.writeMu.Unlock()
	if requestID != "" {
		result, err := json.Marshal(compactResult{Instructions: instructions})
		if err != nil {
			return err
		}
		s.writeMu.Lock()
		created, err := s.q.CreateOperation(ctx, sqlc.CreateOperationParams{UserID: conv.UserID, Key: requestID, BotID: botID, SessionID: sessionID, Action: "compact", Result: string(result)})
		s.writeMu.Unlock()
		if err != nil {
			return err
		}
		if created == 0 {
			receipt, err := s.q.GetOperation(ctx, sqlc.GetOperationParams{UserID: conv.UserID, Key: requestID})
			if err != nil {
				return err
			}
			var prior compactResult
			if receipt.Action != "compact" || receipt.SessionID != sessionID ||
				json.Unmarshal([]byte(receipt.Result), &prior) != nil || prior.Instructions != instructions {
				return ErrOperationID
			}
		}
	}
	s.Changes.Publish(change.TopicSessions)
	s.signal(sessionID)
	return nil
}

// runAction executes Continue or Compact on a writable native session.
// Continue binds a submission receipt (and Task delivery scope when active) so
// tools and stop fencing see the same authority as normal user inputs.
func (s *Service) runAction(ctx context.Context, botID string, sessionID int64, requestID string, compact *string, check controlCheck) error {
	unlock, err := s.lockSession(ctx, sessionID)
	if err != nil {
		return err
	}
	defer unlock()
	release, err := s.enterNative(botID)
	if err != nil {
		return fmt.Errorf("%w: %w", engine.ErrBusy, err)
	}
	defer release()
	if s.leaseUntil.Load() != 0 {
		return engine.ErrMaintenance
	}
	conv, err := s.nonDreamSession(ctx, botID, sessionID)
	if err != nil {
		return err
	}
	if isolatedEventSession(conv.ChannelKey) {
		return eventScopeError()
	}
	if conv.AbortPending != 0 {
		return ErrSessionBusy
	}
	if !conv.ExecutionID.Valid {
		if compact == nil {
			return ErrNothingToContinue
		}
		return ErrNothingToCompact
	}
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return err
	}
	input, err := s.apiActionInput(ctx, bot, conv)
	if err != nil {
		return err
	}
	ref := engine.Ref{BotID: botID, ID: conv.ExecutionID.Int64}
	if compact == nil {
		if requestID == "" {
			return fmt.Errorf("%w: request ID is required", engine.ErrInvalidInput)
		}
		prior, err := s.q.GetSubmission(ctx, requestID)
		if err == nil {
			if prior.SessionID != sessionID || prior.Source != db.SourceUser || prior.Origin != "web" || prior.Content != "" || prior.Attachments != "null" {
				return ErrOperationID
			}
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := s.engine.CheckIdle(ctx, ref); err != nil {
			return err
		}
		err = func() error {
			s.admissionMu.RLock()
			defer s.admissionMu.RUnlock()
			s.writeMu.Lock()
			defer s.writeMu.Unlock()
			if s.leaseUntil.Load() != 0 {
				return engine.ErrMaintenance
			}
			tx, q, err := s.writeTransaction(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback() }()
			c, err := botSession(ctx, q, botID, sessionID)
			if err != nil {
				return err
			}
			if c.AbortPending != 0 {
				return ErrSessionBusy
			}
			// Reject only unadmitted queued inputs; an already-admitted submission
			// whose engine turn just finished (CheckIdle passed) may still be
			// committing settlement in settleNative.
			queued, err := q.CountQueuedSession(ctx, sessionID)
			if err != nil {
				return err
			}
			if queued != 0 {
				return engine.ErrBusy
			}
			now := s.now().UnixMilli()
			created, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
				ID:          requestID,
				SessionID:   sessionID,
				Source:      db.SourceUser,
				Origin:      "web",
				Content:     "",
				Attachments: "null",
				WhenBusy:    "reject",
				CreatedAt:   now,
			})
			if err != nil {
				return err
			}
			if created == 0 {
				return ErrOperationID
			}
			if err := q.AdmitSubmission(ctx, sqlc.AdmitSubmissionParams{
				ID:         requestID,
				AdmittedAt: sql.NullInt64{Int64: now, Valid: true},
			}); err != nil {
				return err
			}
			if _, scoped, err := tasksvc.ActiveDeliveryTask(ctx, q, sessionID); err != nil {
				return err
			} else if scoped {
				if err := tasksvc.BindInput(ctx, q, requestID); err != nil {
					return err
				}
			}
			return tx.Commit()
		}()
		if err != nil {
			return err
		}
		input.OwnerInput = true
		input.Changed = s.activityChanged
		sub, err := s.engine.Continue(ctx, ref, requestID, input)
		if err != nil {
			reason := err.Error()
			if errors.Is(err, engine.ErrBusy) {
				reason = rejectedBusy
			}
			_ = s.settle(context.WithoutCancel(ctx), requestID, engine.Outcome{Status: "unanswered", Reason: reason})
			return err
		}
		s.activityChanged()
		if _, loaded := s.waiting.LoadOrStore(requestID, struct{}{}); !loaded {
			started := s.startWorker(func() {
				err := s.settleNative(sessionID, requestID, sub)
				s.waiting.Delete(requestID)
				if err != nil && s.ctx.Err() == nil {
					receiptTrace(sessionID, requestID).Warn("reconcile execution receipt", "reason", admissionRetryReason(err))
					s.retrySession(s.ctx, sessionID)
				}
			})
			if !started {
				receiptTrace(sessionID, requestID).Warn("input worker did not start")
				s.waiting.Delete(requestID)
			}
		}
		s.signal(sessionID)
		return nil
	}

	if check != nil {
		input.BeforeAdmission = func(ctx context.Context) error {
			return s.checkCompactControl(ctx, check)
		}
	}
	instructions := *compact
	if requestID != "" {
		result, err := json.Marshal(compactResult{Instructions: instructions})
		if err != nil {
			return err
		}
		created, err := s.q.CreateOperation(ctx, sqlc.CreateOperationParams{UserID: conv.UserID, Key: requestID, BotID: botID, SessionID: sessionID, Action: "compact", Result: string(result)})
		if err != nil {
			return err
		}
		if created == 0 {
			receipt, err := s.q.GetOperation(ctx, sqlc.GetOperationParams{UserID: conv.UserID, Key: requestID})
			if err != nil {
				return err
			}
			var prior compactResult
			if receipt.Action != "compact" || receipt.SessionID != sessionID ||
				json.Unmarshal([]byte(receipt.Result), &prior) != nil || prior.Instructions != instructions {
				return ErrOperationID
			}
		}
	}
	err = s.engine.Compact(ctx, ref, instructions, requestID, input)
	if err == nil {
		s.signal(sessionID)
	}
	return err
}

func (s *Service) apiActionInput(ctx context.Context, bot sqlc.Bot, conv sqlc.Session) (engine.Input, error) {
	options, err := s.admissionOptions(ctx, s.q, bot, conv)
	if err != nil {
		return engine.Input{}, err
	}
	if options.CLI {
		return engine.Input{}, ErrCLIAction
	}
	input, err := inputForSession(ctx, s.q, conv, options)
	input.Kind, input.Origin = "message", "web"
	return input, err
}

// compactResult is the operation result of a compaction, keyed by the request ID.
type compactResult struct {
	Instructions string `json:"instructions"`
}

func (s *Service) checkCompactControl(ctx context.Context, check controlCheck) error {
	if check == nil {
		return nil
	}
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	return check(ctx, q)
}

func (s *Service) compactAccount(ctx context.Context, botID string, sessionID int64, instructions, requestID string, check controlCheck) error {
	unlock, err := s.lockSession(ctx, sessionID)
	if err != nil {
		return err
	}
	defer unlock()
	if s.leaseUntil.Load() != 0 {
		return engine.ErrMaintenance
	}
	conv, err := s.nonDreamSession(ctx, botID, sessionID)
	if err != nil {
		return err
	}
	if isolatedEventSession(conv.ChannelKey) {
		return eventScopeError()
	}
	if conv.AbortPending != 0 {
		return ErrSessionBusy
	}
	if !conv.ExecutionID.Valid {
		return ErrNothingToCompact
	}
	if requestID != "" {
		result, err := json.Marshal(compactResult{Instructions: instructions})
		if err != nil {
			return err
		}
		s.writeMu.Lock()
		created, err := s.q.CreateOperation(ctx, sqlc.CreateOperationParams{UserID: conv.UserID, Key: requestID, BotID: botID, SessionID: sessionID, Action: "compact", Result: string(result)})
		s.writeMu.Unlock()
		if err != nil {
			return err
		}
		if created == 0 {
			receipt, err := s.q.GetOperation(ctx, sqlc.GetOperationParams{UserID: conv.UserID, Key: requestID})
			if err != nil {
				return err
			}
			var prior compactResult
			if receipt.Action != "compact" || receipt.SessionID != sessionID ||
				json.Unmarshal([]byte(receipt.Result), &prior) != nil || prior.Instructions != instructions {
				return ErrOperationID
			}
		}
	}
	var beforeAdmission func(context.Context) error
	if check != nil {
		beforeAdmission = func(ctx context.Context) error {
			return s.checkCompactControl(ctx, check)
		}
	}
	err = s.accountTasks.Compact(ctx, conv, instructions, requestID, beforeAdmission)
	if err == nil {
		s.signal(sessionID)
	}
	return err
}

func (s *Service) continueAccount(ctx context.Context, botID string, sessionID int64, requestID string) error {
	unlock, err := s.lockSession(ctx, sessionID)
	if err != nil {
		return err
	}
	defer unlock()
	if s.leaseUntil.Load() != 0 {
		return engine.ErrMaintenance
	}
	conv, err := s.nonDreamSession(ctx, botID, sessionID)
	if err != nil {
		return err
	}
	if isolatedEventSession(conv.ChannelKey) {
		return eventScopeError()
	}
	if conv.AbortPending != 0 {
		return ErrSessionBusy
	}
	if !conv.ExecutionID.Valid {
		return ErrNothingToContinue
	}
	if err := s.accountTasks.Continue(ctx, conv, requestID, s.activityChanged); err != nil {
		return err
	}
	s.signal(sessionID)
	return nil
}
