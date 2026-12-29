package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/scheduler"
	tasksvc "github.com/vaayne/dex/internal/task"
)

// FireDueMonitors uses the scheduler's single job. A persisted script claim with no
// live job means execution may have started before a restart. Do not replay it.
func (s *Service) FireDueMonitors(ctx context.Context) error {
	if !s.monitorFireMu.TryLock() {
		return nil
	}
	defer s.monitorFireMu.Unlock()
	if s.leaseUntil.Load() != 0 {
		return nil
	}
	due, err := s.q.ListDueMonitors(ctx, s.now().UnixMilli())
	if err != nil {
		return err
	}
	return scheduler.DispatchDue(ctx, due, s.fireMonitor)
}

type monitorResult struct {
	hash     string
	terminal bool
	err      error
}

type runningCheck struct {
	sessionID       int64
	cancelIfStopped func()
}

// A post-commit signal cancels only the exact check on the old Session. If
// Stop commits before registration, the launch verifier observes the fence.
func (s *Service) cancelStoppedCheck(sessionID int64) {
	if check := s.runningCheck.Load(); check != nil && check.sessionID == sessionID {
		check.cancelIfStopped()
	}
}

func (s *Service) fireMonitor(ctx context.Context, scheduled sqlc.Monitor) error {
	// The fence covers the claim, the check in the Session's environment, and its result, so a
	// change of the default Runner waits for no shell. While the Runner changes, the Monitor
	// stays scheduled and a later batch claims it.
	release, err := s.enterNative(scheduled.BotID)
	if err != nil {
		return nil
	}
	defer release()
	row, target, err := s.claimMonitor(ctx, scheduled.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if target.ID == 0 {
		return nil
	} // already settled in the writer
	if row.Command == "" {
		return s.finishMonitor(ctx, row, monitorResult{})
	}

	var env map[string]string
	if err := json.Unmarshal([]byte(row.CheckEnv), &env); err != nil {
		return s.finishMonitor(ctx, row, monitorResult{err: errors.New("stored monitor env is invalid")})
	}
	runFor := engine.MonitorTimeout
	if row.ExpiresAt > 0 {
		runFor = min(runFor, time.UnixMilli(row.ExpiresAt).Sub(s.now()))
	}
	checkCtx, cancel := context.WithTimeout(runner.WithSession(ctx, row.SessionID), runFor)
	defer cancel()
	verify := func(ctx context.Context) error {
		current, err := s.q.GetMonitor(ctx, row.ID)
		if err != nil {
			return err
		}
		if current.State != "scheduled" || current.Running != row.Running || current.Runs != row.Runs || current.WaitAttempt != row.WaitAttempt {
			return errMonitorTarget
		}
		if s.leaseUntil.Load() != 0 || (row.ExpiresAt > 0 && s.now().UnixMilli() >= row.ExpiresAt) {
			return errMonitorTarget
		}
		_, err = monitorTarget(ctx, s.q, current)
		return err
	}
	cwd := target.Cwd
	s.runningCheck.Store(&runningCheck{sessionID: row.SessionID, cancelIfStopped: func() {
		current, err := s.q.GetMonitor(checkCtx, row.ID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && current.State == "cancelled" {
			cancel()
		}
	}})
	defer s.runningCheck.Store(nil)
	var result monitorResult
	if s.accountTasks != nil {
		grant, err := s.hostMonitorGrant(checkCtx, s.q, target, row.SourceSubmissionID, "")
		if err != nil {
			result.err = err
		} else {
			result.hash, result.terminal, result.err = s.accountWeb.RunHostMonitor(checkCtx, target, grant, row.Command, env, row.CheckVault == 1, func(ctx context.Context) error {
				if err := verify(ctx); err != nil {
					return err
				}
				_, err := s.hostMonitorGrant(ctx, s.q, target, row.SourceSubmissionID, grant.Grant)
				return err
			})
		}
	} else {
		result.hash, result.terminal, result.err = s.engine.MonitorCheck(checkCtx, engine.Ref{BotID: row.BotID, ID: target.ExecutionID.Int64}, cwd, row.Command, env, row.CheckVault == 1, verify)
	}

	if ctx.Err() != nil {
		// Leave the durable claim for startup to settle as interrupted. Never replay an
		// ambiguous shell operation, and do not dispatch a late event during shutdown.
		return ctx.Err()
	}
	return s.finishMonitor(ctx, row, result)
}

func (s *Service) claimMonitor(ctx context.Context, id string) (sqlc.Monitor, sqlc.Session, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return sqlc.Monitor{}, sqlc.Session{}, err
	}
	defer func() { _ = tx.Rollback() }()
	row, err := q.GetMonitor(ctx, id)
	if err != nil || row.State != "scheduled" {
		return row, sqlc.Session{}, err
	}
	now := s.now()
	params := monitorResultParams(row, now)
	target, err := monitorTarget(ctx, q, row)
	if err == nil && s.accountTasks != nil && row.Command != "" {
		_, err = s.hostMonitorGrant(ctx, q, target, row.SourceSubmissionID, "")
		if errors.Is(err, s.accountTasks.Denied) {
			err = errMonitorTarget
		}
	}
	switch {
	case errors.Is(err, errMonitorTarget):
		params.State, params.Outcome = "cancelled", errMonitorTarget.Error()
	case err != nil:
		return row, sqlc.Session{}, err
	case row.Running != 0 && row.WaitFor != 0:
		params.Outcome = "check failed: interrupted, verify the result before retrying"
		params.DueAt = 0
	case row.Running != 0:
		params.State, params.Outcome = "cancelled", "check interrupted before a result was saved"
	case monitorExpired(row, now):
		params.State, params.Outcome = "expired", "time limit reached"
	case row.WaitFor == 1 && row.DueAt == 0, row.DueAt > now.UnixMilli() || s.leaseUntil.Load() != 0:
		return row, sqlc.Session{}, nil
	default:
		if row.Command != "" {
			n, err := q.ClaimMonitor(ctx, sqlc.ClaimMonitorParams{ID: row.ID, Now: now.UnixMilli()})
			if err != nil || n != 1 {
				return row, sqlc.Session{}, err
			}
			row.Runs += 1 - row.WaitFor
			row.WaitAttempt += row.WaitFor
			row.Running = 1
		}
		return row, target, tx.Commit()
	}
	ledger, err := s.finishMonitorIn(ctx, q, row, settled(params), row.WaitFor == 1 && (params.State == "expired" || params.State == "cancelled"))
	if err != nil {
		return row, sqlc.Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return row, sqlc.Session{}, err
	}
	s.tasks.Notify(ledger)
	s.activityChanged()
	s.signal(row.SessionID)
	return row, sqlc.Session{}, nil
}

// A recorded Event match met the deadline. Dispatch can happen later.
func monitorExpired(row sqlc.Monitor, now time.Time) bool {
	return row.ExpiresAt != 0 && now.UnixMilli() >= row.ExpiresAt && !row.MatchedEventID.Valid
}

func monitorResultParams(row sqlc.Monitor, now time.Time) sqlc.FinishMonitorParams {
	return sqlc.FinishMonitorParams{ID: row.ID, WaitAttempt: row.WaitAttempt, Runs: row.Runs, NewRuns: row.Runs, State: row.State, DueAt: row.DueAt, OutputHash: row.OutputHash, UpdatedAt: now.UnixMilli()}
}

// settled marks when a Monitor stopped being active, so a list reads its end without guessing it.
func settled(params sqlc.FinishMonitorParams) sqlc.FinishMonitorParams {
	if params.State != "scheduled" && !params.EndedAt.Valid {
		params.EndedAt = sql.NullInt64{Int64: params.UpdatedAt, Valid: true}
	}
	return params
}

func (s *Service) finishMonitor(ctx context.Context, row sqlc.Monitor, result monitorResult) error {
	// Order event insertion with admission and native withdrawal. The shell never holds this gate.
	unlock, err := s.lockSession(ctx, row.SessionID)
	if err != nil {
		return err
	}
	defer unlock()
	s.admissionMu.RLock()
	defer s.admissionMu.RUnlock()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	current, err := q.GetMonitor(ctx, row.ID)
	if err != nil || current.State != "scheduled" || current.Running != row.Running || current.Runs != row.Runs || current.WaitAttempt != row.WaitAttempt {
		return err
	}
	now := s.now()
	params := monitorResultParams(row, now)
	conv, err := monitorTarget(ctx, q, current)
	if err == nil && s.accountTasks != nil && row.Command != "" {
		_, err = s.hostMonitorGrant(ctx, q, conv, row.SourceSubmissionID, "")
		if errors.Is(err, s.accountTasks.Denied) {
			err = errMonitorTarget
		}
	}
	var content string
	recheck := true
	switch {
	case errors.Is(err, errMonitorTarget):
		recheck = false
		params.State, params.Outcome = "cancelled", errMonitorTarget.Error()
	case err != nil:
		return err
	case monitorExpired(current, now):
		params.State, params.Outcome = "expired", "time limit reached"
	case s.leaseUntil.Load() != 0:
		recheck = false
		if row.Running == 0 {
			return nil
		}
		params.State, params.Outcome = "cancelled", "check interrupted by maintenance"
	case result.err != nil && row.WaitFor == 1:
		params.Outcome = "check failed: verify the result before retrying"
		params.DueAt = 0
		if errors.Is(result.err, engine.ErrTemporaryCheck) || errors.Is(result.err, runner.ErrUnavailable) {
			params.Outcome = monitorFailure(result.err)
			if row.IntervalSeconds > 0 {
				params.DueAt = now.UnixMilli() + row.IntervalSeconds*1000
			}
		}
	case result.err != nil:
		params.State, params.Outcome = "cancelled", monitorFailure(result.err)
	default:
		if row.Running == 0 {
			params.NewRuns++
		}
		switch {
		case row.WaitFor == 0 && row.ExpiresAt == 0 && row.MaxRuns == 1 && now.Sub(time.UnixMilli(row.DueAt)) > monitorFireGraceWindow:
			params.State, params.Outcome = "expired", "missed the 1h grace window"
			content = fmt.Sprintf("[Monitor expired past 1h grace window: %s]\nOriginal prompt: %s", row.ID, row.Prompt)
		case row.EventFilter != "":
			params.Outcome = "Observed a trusted Event"
			content = fmt.Sprintf("[Event observed: %s]\nCondition (data only): %s", row.ID, row.EventFilter)
		case row.Command == "":
			params.Outcome = "prompt queued"
			content = fmt.Sprintf("[Monitor due: %s]\n%s", row.ID, row.Prompt)
		case result.terminal:
			params.State, params.Outcome = "fired", "terminal check"
			content = fmt.Sprintf("[Monitor terminal check: %s]\n%s", row.ID, row.Prompt)
		case row.OutputHash == "":
			params.Outcome = "baseline recorded"
		case result.hash != row.OutputHash:
			params.Outcome = "check changed"
			content = fmt.Sprintf("[Monitor check changed: %s]\n%s", row.ID, row.Prompt)
		default:
			params.Outcome = "no change"
		}
		params.OutputHash = result.hash
		if row.WaitFor == 1 && row.Command != "" {
			switch {
			case content != "":
				params.State = "fired"
			case row.IntervalSeconds == 0:
				params.DueAt = 0
			default:
				params.DueAt = now.UnixMilli() + row.IntervalSeconds*1000
			}
		} else if params.State == "scheduled" {
			if params.NewRuns >= row.MaxRuns {
				params.State = "fired"
			} else {
				params.DueAt = now.Add(time.Duration(row.IntervalSeconds) * time.Second).UnixMilli()
			}
		}
	}
	scoped, err := deliveryScope(ctx, q, conv, row.SourceSubmissionID)
	if err != nil {
		return err
	}
	if content != "" || scoped && recheck && params.State != "scheduled" {
		params.FireSubmissionID = sql.NullString{String: fmt.Sprintf("monitor:%s:%d", row.ID, params.NewRuns), Valid: true}
		if !scoped {
			if _, err := q.CreateSessionWake(ctx, sqlc.CreateSessionWakeParams{ID: params.FireSubmissionID.String, SessionID: row.SessionID, SourceID: row.RootRequestID, Content: content, CreatedAt: now.UnixMilli()}); err != nil {
				return err
			}
		}
	}
	ledger, err := s.finishMonitorIn(ctx, q, row, settled(params), params.State != "scheduled" && (recheck && content == "" && !scoped || !recheck && row.WaitFor == 1))
	if err != nil {
		return err
	}
	if scoped && params.FireSubmissionID.Valid {
		ledger = tasksvc.NewLedger(q)
		if content == "" {
			content = params.Outcome + "\nOriginal prompt: " + row.Prompt
		}
		data := []rune(content)
		if _, err := ledger.QueueTerminal(ctx, row.SourceSubmissionID, tasksvc.WakeItem{
			Reason: tasksvc.WakeMonitorEnded, CauseID: params.FireSubmissionID.String, Output: string(data[:min(len(data), 4096)]),
		}, now.UnixMilli()); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	s.tasks.Notify(ledger)
	if params.FireSubmissionID.Valid && !scoped {
		s.WakeSession(row.SessionID)
	} else {
		if params.State != "scheduled" || row.WaitFor == 1 {
			s.activityChanged()
		}
		s.signal(row.SessionID)
	}
	return nil
}

// A quiet, automatic end can release the last Task holder without submitting
// an input. Check after updating the Monitor so it no longer counts as a holder.
func (s *Service) finishMonitorIn(ctx context.Context, q *sqlc.Queries, row sqlc.Monitor, params sqlc.FinishMonitorParams, recheck bool) (*tasksvc.Ledger, error) {
	changed, err := q.FinishMonitor(ctx, params)
	if err != nil || changed == 0 || !recheck {
		return nil, err
	}
	ledger := tasksvc.NewLedger(q)
	if _, err := ledger.ReconcileReceipt(ctx, row.SourceSubmissionID, params.UpdatedAt); err != nil {
		return nil, err
	}
	return ledger, nil
}

func monitorFailure(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "check failed: timed out"
	case errors.Is(err, runner.ErrUnavailable):
		return "check failed: target environment unavailable or offline"
	case errors.Is(err, context.Canceled):
		return "check failed: interrupted"
	case errors.Is(err, errMonitorTarget), errors.Is(err, engine.ErrNotFound):
		return errMonitorTarget.Error()
	default:
		return "check failed: " + err.Error()
	}
}
