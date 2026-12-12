package session

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

// CancelSession withdraws the input of this session and requests cancellation of its run. It does
// not reach child sessions: each one has its own Stop.
func (s *Service) CancelSession(ctx context.Context, botID string, id int64) error {
	return s.cancelSession(ctx, botID, id, nil)
}

// StopChannelCommand saves the answer in the withdrawal transaction.
// A repeated channel command can finish its receipt without stopping later work.
func (s *Service) StopChannelCommand(ctx context.Context, botID string, id int64, sourceKey, answer string) error {
	return s.cancelSession(ctx, botID, id, &sqlc.SaveChannelCommandAnswerParams{SourceKey: sourceKey, Answer: answer})
}

func (s *Service) cancelSession(ctx context.Context, botID string, id int64, command *sqlc.SaveChannelCommandAnswerParams) error {
	if _, err := s.Get(ctx, botID, id); err != nil {
		return err
	}
	if command == nil && s.tasks != nil {
		if handled, err := s.tasks.StopDeliverySession(ctx, botID, id); handled || err != nil {
			return err
		}
	}

	unlock, err := s.lockSession(ctx, id)
	if err != nil {
		return err
	}
	w, err := s.withdraw(ctx, botID, id, command)
	unlock()
	if err != nil {
		return err
	}
	s.signal(id)
	if s.notify != nil {
		s.notify(w.channelKey)
	}
	var stopErr error
	gate := s.sessionGate(id)
	select {
	case gate.token <- struct{}{}:
		callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Second)
		err := s.reconcileStop(callCtx, id)
		cancel()
		if err != nil {
			s.retrySession(ctx, id)
			if !errors.Is(err, errStopPending) {
				stopErr = err
			}
		}
		<-gate.token
	default:
		// An active target owner will release the gate and wake dispatch.
	}
	s.Wake()
	return stopErr
}

type withdrawal struct {
	channelKey string
}

// Withdraw takes the writer before reading. Stop acts on this session only: its child sessions keep
// running, and their results reach it as new input.
func (s *Service) withdraw(ctx context.Context, botID string, id int64, command *sqlc.SaveChannelCommandAnswerParams) (withdrawal, error) {
	s.admissionMu.RLock()
	defer s.admissionMu.RUnlock()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return withdrawal{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if command != nil {
		if err := s.checkChannelCommand(ctx, q, command.SourceKey, botID, id); err != nil {
			return withdrawal{}, err
		}
	}
	c, err := q.GetSessionToStop(ctx, sqlc.GetSessionToStopParams{BotID: botID, SessionID: id})
	if err != nil {
		return withdrawal{}, err
	}
	now := sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}
	if c.ChannelKey == MainKey {
		// Session cancellation withdraws the Inbox, so no task Stop needs to resume it.
		if err := q.SupersedeMainTurnStops(ctx, c.ID); err != nil {
			return withdrawal{}, err
		}
		if s.discardStagedIn != nil {
			if err := s.discardStagedIn(ctx, q, botID); err != nil {
				return withdrawal{}, err
			}
		}
	}
	if err := q.InsertStoppedOutboxForSession(ctx, sqlc.InsertStoppedOutboxForSessionParams{BotID: c.BotID, SessionID: c.ID, Now: now.Int64}); err != nil {
		return withdrawal{}, err
	}
	stopped, err := q.StopSessionSubmissions(ctx, sqlc.StopSessionSubmissionsParams{SessionID: c.ID, Now: now})
	if err != nil {
		return withdrawal{}, err
	}
	if stopped > 0 && c.ParentID.Valid {
		if err := q.ProjectTaskChildSession(ctx, c.ID); err != nil {
			return withdrawal{}, err
		}
	}
	if err := q.RequestExecutionAbort(ctx, c.ID); err != nil {
		return withdrawal{}, err
	}
	if err := q.DismissQuestions(ctx, sqlc.DismissQuestionsParams{SessionID: c.ID, Now: now}); err != nil {
		return withdrawal{}, err
	}
	if _, err := q.CancelMonitorsBySession(ctx, sqlc.CancelMonitorsBySessionParams{SessionID: c.ID, UpdatedAt: now.Int64}); err != nil {
		return withdrawal{}, err
	}
	if command != nil {
		if err := q.SaveChannelCommandAnswer(ctx, *command); err != nil {
			return withdrawal{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return withdrawal{}, err
	}
	s.activityChanged()
	s.Changes.Publish(change.TopicAutomations)
	return withdrawal{channelKey: c.ChannelKey}, nil
}

var errStopPending = errors.New("session cancellation is pending")

// reconcileStop owns only the target gate. All native calls run outside the control writer.
func (s *Service) reconcileStop(ctx context.Context, id int64) error {
	c, err := s.q.GetSessionForStop(ctx, id)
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
		s.sessionGate(id).acpBlocked.Store(false)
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
		if err := s.finishParentInputStop(ctx, id, request, outcome); err != nil {
			return err
		}
		if outcome != engine.Placed {
			s.sessionGate(id).acpBlocked.Store(false)
			s.signal(id)
		}
	}
	return s.reconcileMainStops(ctx, id, ref)
}

func (s *Service) finishParentInputStop(ctx context.Context, childID int64, request string, outcome engine.Withdrawal) error {
	if outcome == engine.Placed {
		return s.q.FinishParentInputStop(ctx, request)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := stopParentInput(ctx, q, childID, request, s.now().UnixMilli()); err != nil {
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

func stopParentInput(ctx context.Context, q *sqlc.Queries, childID int64, request string, now int64) error {
	stopped, err := q.StopSubmission(ctx, sqlc.StopSubmissionParams{ID: request, Now: sql.NullInt64{Int64: now, Valid: true}})
	if err != nil || stopped == 0 {
		return err
	}
	return q.ProjectTaskChildSession(ctx, childID)
}
