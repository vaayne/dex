package session

import (
	"context"
	"database/sql"
	"errors"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

// RecoverSessions registers pending stops before any Harness can resume. This includes retired
// group sessions from the bot store. It also settles interrupted parent turns without replay,
// since their side effects are not known. The child stays open for session_send.
func (s *Service) RecoverSessions(ctx context.Context) error {
	children, err := s.q.ListRecoveryChildren(ctx)
	if err != nil {
		return err
	}
	for _, c := range children {
		if err := s.recoverChild(ctx, c); err != nil {
			return err
		}
	}
	if s.engine == nil && (s.accountTasks == nil || s.accountTasks.Recover == nil) {
		return nil
	}
	aborts, err := s.q.ListPendingExecutionAborts(ctx)
	if err != nil {
		return err
	}
	stops, err := s.q.ListRecoveryParentInputStops(ctx)
	if err != nil {
		return err
	}
	if s.engine != nil {
		refs := make([]engine.Ref, 0, len(aborts))
		for _, c := range aborts {
			if c.ExecutionID.Valid {
				refs = append(refs, engine.Ref{BotID: c.BotID, ID: c.ExecutionID.Int64})
			}
		}
		var withdrawals []engine.RecoveryWithdrawal
		for _, stop := range stops {
			withdrawals = append(withdrawals, engine.RecoveryWithdrawal{Ref: engine.Ref{BotID: stop.BotID, ID: stop.ExecutionID.Int64}, RequestID: stop.ID})
		}
		return s.engine.Recover(ctx, refs, withdrawals...)
	}
	userRefs := map[string][]engine.Ref{}
	userWithdrawals := map[string][]engine.RecoveryWithdrawal{}
	for _, c := range aborts {
		if !c.ExecutionID.Valid {
			continue
		}
		conv, err := s.q.GetSession(ctx, c.ID)
		if err != nil {
			continue
		}
		runtime, err := s.q.StoredTaskRuntime(ctx, sqlc.StoredTaskRuntimeParams{UserID: conv.UserID, BotID: conv.BotID})
		if err != nil {
			continue
		}
		userRefs[conv.UserID] = append(userRefs[conv.UserID], engine.Ref{BotID: runtime, ID: c.ExecutionID.Int64})
	}
	for _, stop := range stops {
		if !stop.ExecutionID.Valid {
			continue
		}
		sub, err := s.q.GetSubmission(ctx, stop.ID)
		if err != nil {
			continue
		}
		conv, err := s.q.GetSession(ctx, sub.SessionID)
		if err != nil {
			continue
		}
		runtime, err := s.q.StoredTaskRuntime(ctx, sqlc.StoredTaskRuntimeParams{UserID: conv.UserID, BotID: conv.BotID})
		if err != nil {
			continue
		}
		userWithdrawals[conv.UserID] = append(userWithdrawals[conv.UserID], engine.RecoveryWithdrawal{
			Ref: engine.Ref{BotID: runtime, ID: stop.ExecutionID.Int64}, RequestID: stop.ID,
		})
	}
	seenUsers := map[string]bool{}
	for user := range userRefs {
		seenUsers[user] = true
	}
	for user := range userWithdrawals {
		seenUsers[user] = true
	}
	for user := range seenUsers {
		if err := s.accountTasks.Recover(ctx, user, userRefs[user], userWithdrawals[user]...); err != nil {
			return err
		}
	}
	return nil
}

type recoveredInput struct {
	id      string
	outcome engine.Outcome
}

// recoverChild settles the pending inputs of one child from the native state of each. Native
// admission and its receipt are two commits, so the receipt cannot tell which inputs entered a run.
// A run that a restart cut off is aborted. Every input that waited behind it is withdrawn, whether
// it sits in the native queue or only in the control database, and the result of the interrupted
// turn counts them.
func (s *Service) recoverChild(ctx context.Context, c sqlc.ListRecoveryChildrenRow) error {
	ref := engine.Ref{BotID: c.BotID, ID: c.ExecutionID.Int64}
	pending, err := s.q.ListChildPending(ctx, c.ID)
	if err != nil {
		return err
	}
	var settled, running, waiting []recoveredInput
	interrupted := false
	for _, p := range pending {
		// A CLI claim can recover its result without replaying the CLI prompt.
		// A past CLI binding does not change recovery of a later API turn.
		if _, err := s.q.GetCliAttempt(ctx, p.ID); err == nil {
			continue
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var recovered engine.Recovered
		switch {
		case s.engine != nil:
			recovered, err = s.engine.RecoveryOutcome(ctx, ref, p.ID)
		case s.accountTasks != nil && s.accountTasks.RecoveryOutcome != nil:
			conv, cErr := s.q.GetSession(ctx, c.ID)
			if cErr != nil {
				return cErr
			}
			recovered, err = s.accountTasks.RecoveryOutcome(ctx, conv, p.ID)
		default:
			continue
		}
		if err != nil {
			return err
		}
		in := recoveredInput{id: p.ID}
		switch recovered.State {
		case engine.RecoverySettled:
			in.outcome = recovered.Outcome
			if p.StopRequested != 0 && in.outcome.Reason == "aborted" {
				in.outcome.Reason = "stopped"
			}
			settled = append(settled, in)
		case engine.RecoveryPlaced:
			in.outcome = engine.Outcome{Status: "unanswered", Reason: "interrupted"}
			// A run of user input resumes by itself. Only a parent turn in the run interrupts it.
			interrupted = interrupted || p.FromParent
			running = append(running, in)
		case engine.RecoveryQueued, engine.RecoveryAbsent:
			in.outcome = engine.Outcome{Status: "unanswered", Reason: "withdrawn"}
			waiting = append(waiting, in)
		}
	}
	withdrawn := 0
	if interrupted {
		settled = append(append(settled, running...), waiting...)
		withdrawn = len(waiting)
	}
	if len(settled) == 0 {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	ledger := tasksvc.NewLedger(q)
	var parents []int64
	for _, in := range settled {
		if in.outcome.Reason == "stopped" {
			if err := stopParentInput(ctx, q, in.id, s.now().UnixMilli()); err != nil {
				return err
			}
			continue
		}
		// Only an interrupted turn names the withdrawn inputs: they waited behind it.
		count := 0
		if in.outcome.Reason == "interrupted" {
			count = withdrawn
		}
		result, err := s.settleIn(ctx, q, ledger, in.id, in.outcome, count, nil)
		if err != nil {
			return err
		}
		if result.parent != 0 {
			parents = append(parents, result.parent)
		}
	}
	if interrupted {
		if err := q.RequestExecutionAbort(ctx, c.ID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.tasks.Notify(ledger)
	s.signal(c.ID)
	for _, parent := range parents {
		s.signal(parent)
	}
	return nil
}
