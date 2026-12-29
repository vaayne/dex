package session

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

// StopChannelCommand saves the answer in the withdrawal transaction.
// A repeated channel command can finish its receipt without stopping later work.
func (s *Service) StopChannelCommand(ctx context.Context, botID string, id int64, sourceKey, answer string) error {
	return s.cancelSession(ctx, botID, id, &sqlc.SaveChannelCommandAnswerParams{SourceKey: sourceKey, Answer: answer})
}

func (s *Service) cancelSession(ctx context.Context, botID string, id int64, command *sqlc.SaveChannelCommandAnswerParams) error {
	return s.cancelAuthorizedSession(ctx, botID, id, command, nil)
}

type stopControl func(context.Context, *sqlc.Queries, *tasksvc.Ledger, int64) error

func (s *Service) cancelAuthorizedSession(ctx context.Context, botID string, id int64, command *sqlc.SaveChannelCommandAnswerParams, control stopControl) error {
	unlock, err := s.lockSession(ctx, id)
	if err != nil {
		return err
	}
	channelKey, err := s.withdraw(ctx, botID, id, command, control)
	unlock()
	if err != nil {
		return err
	}
	s.signal(id)
	if s.notify != nil {
		s.notify(channelKey)
	}
	release, ok := s.tryDelivery(s.sessionGate(id))
	if !ok {
		return nil
	}
	defer release()
	callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Second)
	defer cancel()
	reconcile := s.reconcileStop
	if s.engine == nil && s.accountTasks != nil && s.accountTasks.Stop != nil {
		reconcile = s.reconcileAccountTaskStop
	}
	if err := reconcile(callCtx, id); err != nil {
		s.retrySession(ctx, id)
		if !errors.Is(err, errStopPending) {
			return err
		}
	}
	return nil
}

// Withdraw takes the writer before reading. Stop acts on this session only: its child sessions keep
// running, and their results reach it as new input.
func (s *Service) withdraw(ctx context.Context, botID string, id int64, command *sqlc.SaveChannelCommandAnswerParams, control stopControl) (string, error) {
	s.admissionMu.RLock()
	defer s.admissionMu.RUnlock()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if command != nil {
		if err := s.checkChannelCommand(ctx, q, command.SourceKey, botID, id); err != nil {
			return "", err
		}
	}
	c, err := botSession(ctx, q, botID, id)
	if err != nil {
		return "", err
	}
	now := sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}
	ledger := tasksvc.NewLedger(q)
	switch {
	case control != nil:
		if err := control(ctx, q, ledger, now.Int64); err != nil {
			return "", err
		}
	case c.ChannelKey == MainKey:
		// Session cancellation withdraws the Inbox, so no task Stop needs to resume it.
		if err := q.SupersedeMainTurnStops(ctx, c.ID); err != nil {
			return "", err
		}
		if s.discardStagedIn != nil {
			if err := s.discardStagedIn(ctx, q, botID); err != nil {
				return "", err
			}
		}
	case s.tasks != nil:
		if _, err := ledger.StopDeliverySession(ctx, c.BotID, c.ID, now.Int64); err != nil {
			return "", err
		}
	}
	if err := q.InsertStoppedOutboxForSession(ctx, sqlc.InsertStoppedOutboxForSessionParams{BotID: c.BotID, SessionID: c.ID, Now: now.Int64}); err != nil {
		return "", err
	}
	if subscriptionID, ok := eventSubscriptionID(c.ChannelKey); ok {
		if err := q.StopSortingBatch(ctx, sqlc.StopSortingBatchParams{SessionID: c.ID, SubscriptionID: subscriptionID, LastError: eventBatchStopped}); err != nil {
			return "", err
		}
	}
	if _, err := q.StopSessionSubmissions(ctx, sqlc.StopSessionSubmissionsParams{SessionID: c.ID, Now: now}); err != nil {
		return "", err
	}
	// A queued action is input this session has not admitted either. Keeping it would compact the
	// session, or start a compact turn of the CLI, right after the Owner stopped it.
	if err := q.DeleteSessionActionsForSession(ctx, c.ID); err != nil {
		return "", err
	}
	if err := db.RequestSessionStop(ctx, q, c.ID, now.Int64); err != nil {
		return "", err
	}
	if command != nil {
		if err := q.SaveChannelCommandAnswer(ctx, *command); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	s.tasks.Notify(ledger)
	s.activityChanged()
	s.Changes.Publish(change.TopicAutomations)
	return c.ChannelKey, nil
}

var errStopPending = errors.New("session cancellation is pending")

// reconcileStop owns only the target gate. All native calls run outside the control writer.
func (s *Service) reconcileStop(ctx context.Context, id int64) error {
	c, err := s.q.GetSession(ctx, id)
	if err != nil {
		return err
	}
	ref := engine.Ref{BotID: c.BotID, ID: c.ExecutionID.Int64}
	if c.AbortPending != 0 {
		callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Second)
		defer cancel()
		s.stopBackground(callCtx, []int64{id})
		if c.ExecutionID.Valid {
			if err := s.engine.StopSession(callCtx, ref); err != nil && !errors.Is(err, engine.ErrNotFound) {
				if errors.Is(err, engine.ErrModelsPending) || errors.Is(err, engine.ErrMaintenance) {
					return errStopPending
				}
				slog.Warn("cancel native execution", "session", id, "native_conversation_id", ref.ID, "reason", admissionRetryReason(err))
				return err
			}
		}
		if err := s.q.FinishExecutionAbort(callCtx, id); err != nil {
			return err
		}
		s.sessionGate(id).cliBlocked.Store(false)
	}
	pending, err := s.q.ListParentInputStops(ctx, id)
	if err != nil {
		return err
	}
	for _, request := range pending {
		outcome := engine.NotAdmitted
		if c.ExecutionID.Valid {
			outcome, err = s.engine.Withdraw(ctx, ref, request)
			if err != nil {
				return err
			}
		}
		// The exact request still belongs to this snapshot. A placed input keeps running.
		if err := s.finishParentInputStop(ctx, request, outcome); err != nil {
			return err
		}
		if outcome != engine.Placed {
			s.sessionGate(id).cliBlocked.Store(false)
			s.signal(id)
		}
	}
	return s.reconcileMainStops(ctx, id, ref)
}

func (s *Service) finishParentInputStop(ctx context.Context, request string, outcome engine.Withdrawal) error {
	if outcome == engine.Placed {
		return s.q.FinishParentInputStop(ctx, request)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := stopParentInput(ctx, q, request, s.now().UnixMilli()); err != nil {
		return err
	}
	if err := q.FinishParentInputStop(ctx, request); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.activityChanged()
	return nil
}

func stopParentInput(ctx context.Context, q *sqlc.Queries, request string, now int64) error {
	_, err := q.StopSubmission(ctx, sqlc.StopSubmissionParams{ID: request, Now: sql.NullInt64{Int64: now, Valid: true}})
	return err
}
