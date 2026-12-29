package task

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

const (
	checkDelay = 20 * time.Minute
	stallDelay = 2 * time.Hour
)

// DeliveryTask resolves the scope of the responsible Session, a managed fork
// in the current generation, or one of their descendants.
func DeliveryTask(ctx context.Context, q *sqlc.Queries, sessionID int64) (sqlc.Task, bool, error) {
	t, err := q.SessionDeliveryTask(ctx, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return t, false, nil
	}
	return t, err == nil, err
}

// ActiveDeliveryTask keeps delivery scoped while the Task is in progress or in review.
func ActiveDeliveryTask(ctx context.Context, q *sqlc.Queries, sessionID int64) (sqlc.Task, bool, error) {
	t, ok, err := DeliveryTask(ctx, q, sessionID)
	if err != nil || !ok || (t.Status != StatusInProgress && t.Status != StatusInReview) {
		return sqlc.Task{}, false, err
	}
	return t, true, nil
}

// TouchProgress advances the Task progress clock (last_milestone_at), clears
// any active attention reason, and arms next_check_at while in_progress.
func TouchProgress(ctx context.Context, q *sqlc.Queries, t sqlc.Task, now int64) (sqlc.Task, error) {
	at := max(t.LastMilestoneAt, now)
	return q.TouchTaskMilestone(ctx, sqlc.TouchTaskMilestoneParams{
		ID:          t.ID,
		Generation:  t.Generation,
		At:          at,
		NextCheckAt: at + checkDelay.Milliseconds(),
	})
}

// BindInput associates the new receipt with the current generation of the
// delivery of its Session in the writer and advances the Task progress clock.
func BindInput(ctx context.Context, q *sqlc.Queries, id string) error {
	sub, err := q.GetSubmission(ctx, id)
	if err != nil {
		return err
	}
	t, ok, err := DeliveryTask(ctx, q, sub.SessionID)
	if err != nil || !ok {
		return cmp.Or(err, ErrConflict)
	}
	n, err := q.BindTaskInput(ctx, sqlc.BindTaskInputParams{ID: id, TaskID: t.ID, Generation: t.Generation})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	_, err = TouchProgress(ctx, q, t, sub.CreatedAt)
	return err
}

func (l *Ledger) startDelivery(ctx context.Context, t sqlc.Task, now int64) (sqlc.Task, error) {
	return l.startDeliveryFrom(ctx, t, "", now)
}

func (l *Ledger) startDeliveryFrom(ctx context.Context, t sqlc.Task, sourceID string, now int64) (sqlc.Task, error) {
	if t.Status != StatusInProgress {
		return t, nil
	}
	config, err := l.q.GetTaskEphemeralConfig(ctx, t.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return t, err
	}
	if t.ResponsibleSessionID.Valid {
		expired, err := l.taskRunnerDeliveryExpired(ctx, t)
		if err != nil {
			return t, err
		}
		if !expired {
			return t, nil
		}
		t, err = l.q.ClearTaskRunnerResponsibility(ctx, t.ID)
		if err != nil {
			return t, err
		}
	}
	if config.TaskID != "" && l.preparedRunner == "" {
		l.pendingDelivery = t
		return t, nil
	}
	if config.TaskID != "" {
		lease, err := l.q.GetTaskRunnerLease(ctx, sqlc.GetTaskRunnerLeaseParams{TaskID: t.ID, Generation: t.Generation})
		if err != nil || lease.RunnerID != l.preparedRunner {
			return t, errors.Join(ErrConflict, err)
		}
		row, err := l.q.GetDockerRunner(ctx, lease.RunnerID)
		if err != nil || row.Phase != "ready" {
			return t, errors.Join(ErrConflict, err)
		}
	}
	// Clear pending receipts left by older generations before reusing their Session.
	if _, err := l.q.StopSupersededTaskInputs(ctx, sqlc.StopSupersededTaskInputsParams{TaskID: t.ID, Now: sql.NullInt64{Int64: now, Valid: true}}); err != nil {
		return t, err
	}
	// Reuse the earliest linked top-level Session of the current Assignee Bot.
	var conv sqlc.Session
	if config.TaskID != "" {
		conv, err = l.q.TaskRunnerDeliverySession(ctx, sqlc.TaskRunnerDeliverySessionParams{TaskID: t.ID, Generation: t.Generation, BotID: t.AssigneeBotID})
	} else {
		search := sqlc.TaskDeliverySessionParams{TaskID: t.ID, BotID: t.AssigneeBotID}
		if l.authorizeDelivery != nil {
			search.AccountDelivery = 1
		}
		conv, err = l.q.TaskDeliverySession(ctx, search)
	}
	created := false
	if errors.Is(err, sql.ErrNoRows) {
		created = true
		// The responsible Session is the only relation to the Task. Its key is a plain chat key.
		conv, err = l.q.EnsureSession(ctx, sqlc.EnsureSessionParams{
			UserID: t.UserID,
			BotID:  t.AssigneeBotID, ChannelKey: "chat:" + uuid.NewV7().String(),
			Title: t.Title, CreatedAt: now,
		})
	}
	if err != nil {
		return t, err
	}
	if created && config.TaskID != "" {
		if _, err := l.q.SetSessionRunner(ctx, sqlc.SetSessionRunnerParams{ID: conv.ID, BotID: conv.BotID, RunnerID: l.preparedRunner}); err != nil {
			return t, err
		}
		if err := l.q.SetSessionCwd(ctx, sqlc.SetSessionCwdParams{ID: conv.ID, BotID: conv.BotID, Cwd: config.Workdir}); err != nil {
			return t, err
		}
		if err := l.q.GrantTaskRunnerSession(ctx, sqlc.GrantTaskRunnerSessionParams{
			TaskID: t.ID, Generation: t.Generation, SessionID: conv.ID, BotID: conv.BotID,
		}); err != nil {
			return t, err
		}
	} else if created && t.Generation == 1 {
		if sourceID == "" {
			sourceID, err = l.q.TaskCreationSource(ctx, t.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return t, err
			}
		}
		if sourceID != "" {
			prior, err := l.q.TaskGrantSelection(ctx, sqlc.TaskGrantSelectionParams{SourceID: sourceID, UserID: conv.UserID, BotID: conv.BotID})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return t, err
			}
			if err == nil {
				access, err := l.q.RunnerAccess(ctx, sqlc.RunnerAccessParams{BotID: conv.BotID, TargetID: prior.RunnerID})
				if err != nil {
					return t, err
				}
				if !access.TaskTemporary && (!access.ManagedTarget || access.BotBound) {
					if _, err := l.q.SetSessionRunner(ctx, sqlc.SetSessionRunnerParams{ID: conv.ID, BotID: conv.BotID, RunnerID: prior.RunnerID}); err != nil {
						return t, err
					}
					if err := l.q.SetSessionCwd(ctx, sqlc.SetSessionCwdParams{ID: conv.ID, BotID: conv.BotID, Cwd: prior.Cwd}); err != nil {
						return t, err
					}
				}
			}
		}
	}

	t, err = l.q.SetTaskResponsibility(ctx, sqlc.SetTaskResponsibilityParams{
		SessionID: sql.NullInt64{Int64: conv.ID, Valid: true}, ID: t.ID,
		At: now, NextCheckAt: sql.NullInt64{Int64: now + checkDelay.Milliseconds(), Valid: true},
	})
	if err != nil {
		return t, err
	}
	if _, err := l.q.LinkTaskSession(ctx, sqlc.LinkTaskSessionParams{TaskID: t.ID, SessionID: conv.ID, LinkedAt: now}); err != nil {
		return t, err
	}
	if created {
		conv, err = l.q.GetSession(ctx, conv.ID)
		if err != nil {
			return t, err
		}
	}
	if l.authorizeDelivery != nil {
		grant, err := l.authorizeDelivery(ctx, l.q, conv)
		if err != nil {
			return t, err
		}
		if err := l.q.SetTaskDeliveryGrant(ctx, sqlc.SetTaskDeliveryGrantParams{TaskID: t.ID, UserID: t.UserID, Generation: t.Generation, Grant: grant}); err != nil {
			return t, err
		}
	}
	return t, l.queueDeliveryStart(ctx, t, config.PendingWakeEntryID, now)
}

func (l *Ledger) queueDeliveryStart(ctx context.Context, t sqlc.Task, pending sql.NullInt64, now int64) error {
	if pending.Valid {
		// The stored starting entry was selected as a Manager steer even if
		// it predates the Timeline metadata marker.
		entries, err := l.q.ListDeferredTaskRunnerSteers(ctx, sqlc.ListDeferredTaskRunnerSteersParams{
			TaskID: t.ID, StartEntryID: pending.Int64,
		})
		if err != nil {
			return err
		}
		for _, entry := range entries {
			l.lastEntryID = max(l.lastEntryID, entry.ID)
			queued, err := l.queueDecision(ctx, t.AssigneeBotID, t, timelineEntryWake(t, entry), "steer", now)
			if err != nil || !queued {
				return cmp.Or(err, ErrConflict)
			}
		}
		if err := l.q.ClearTaskRunnerPendingWake(ctx, t.ID); err != nil || len(entries) > 0 {
			return err
		}
	}
	_, err := l.queueWake(ctx, t.AssigneeBotID, t, WakeAssigned, now)
	return err
}

func (l *Ledger) taskRunnerDeliveryExpired(ctx context.Context, t sqlc.Task) (bool, error) {
	if _, err := l.q.GetTaskEphemeralConfig(ctx, t.ID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	session, err := l.q.TaskRunnerDeliverySession(ctx, sqlc.TaskRunnerDeliverySessionParams{TaskID: t.ID, Generation: t.Generation, BotID: t.AssigneeBotID})
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return session.ID != t.ResponsibleSessionID.Int64, err
}

// DecisionContext is bounded control context, not a grant. It excludes Source text and evidence bodies.
func DecisionContext(ctx context.Context, q *sqlc.Queries, t sqlc.Task) (string, error) {
	title, err := ModelTitle(ctx, q, t)
	if err != nil {
		return "", err
	}
	blockers, err := ComputeBlockers(ctx, q, t)
	if err != nil {
		return "", err
	}
	for i := range blockers {
		blockers[i].Question = ""
	}
	goal, err := q.GetTaskGoal(ctx, t.ID)
	if err != nil {
		return "", err
	}
	brief := struct {
		Title, Key, ID, Goal, Criteria, Limits, Result string
		Revision                                       int64
		Blockers                                       []Blocker
	}{title, FormatKey(t.Number), t.ID, goal, t.AcceptanceCriteria,
		"Delivery Session. Use task_read for Task details and task_post for progress notes. Verify the outcome, then call task_update with status in_review and concrete evidence in result. Only the assigned Bot’s Main Session or the Owner can mark the Task done. If questions are available and permitted, use ask_user for missing prerequisites or Owner decisions. No implied authorization for external effects.",
		t.AcceptanceResult, t.Revision, blockers[:min(len(blockers), 16)]}
	for _, text := range []*string{&brief.Goal, &brief.Criteria, &brief.Result} {
		r := []rune(*text)
		*text = string(r[:min(len(r), 2000)])
	}
	data, err := json.Marshal(brief)
	return string(data), err
}

// fenceDelivery invalidates the old generation before cancellation can reach
// a Runner. The dispatcher reconciles only these recorded Session IDs.
func (l *Ledger) fenceDelivery(ctx context.Context, t sqlc.Task, now int64) (sqlc.Task, error) {
	q := l.q
	ids, err := q.ListTaskScopeSessions(ctx, t.ID)
	if err != nil {
		return t, err
	}
	updated, err := q.FenceTaskScope(ctx, t.ID)
	if err != nil {
		return updated, err
	}
	if err := q.ClearTaskRunnerPendingWake(ctx, t.ID); err != nil {
		return updated, err
	}
	if _, err := q.StopSupersededTaskInputs(ctx, sqlc.StopSupersededTaskInputsParams{TaskID: updated.ID, Now: sql.NullInt64{Int64: now, Valid: true}}); err != nil {
		return updated, err
	}
	return updated, l.retireSessions(ctx, ids, now)
}

func (l *Ledger) retireSessions(ctx context.Context, ids []int64, now int64) error {
	for _, id := range ids {
		if err := db.RequestSessionStop(ctx, l.q, id, now); err != nil {
			return err
		}
		l.wakeSessions = append(l.wakeSessions, id)
	}
	return nil
}

func (l *Ledger) deliveryAction(ctx context.Context, t sqlc.Task, action string, actor Actor, now int64) (sqlc.Task, error) {
	if action != "stop" {
		return t, ErrInvalid
	}
	if t.Status == StatusReady && !t.ResponsibleSessionID.Valid {
		return t, nil
	}
	if !IsOpenStatus(t.Status) {
		return t, ErrConflict
	}
	updated, err := l.fenceDelivery(ctx, t, now)
	if err != nil {
		return updated, err
	}
	updated, _, err = l.append(ctx, actor, updated, StatusReady, updated.Title,
		sqlc.InsertTaskEntryParams{Kind: KindStatus, MetaJson: statusMeta(StatusReady), Content: "Task stopped", CreatedAt: now})
	return updated, err
}

// StopManagedDelivery stops the selected generation in the caller's writer.
func (l *Ledger) StopManagedDelivery(ctx context.Context, expected sqlc.Task, actor Actor, now int64) error {
	t, ok, err := ActiveDeliveryTask(ctx, l.q, expected.ResponsibleSessionID.Int64)
	if err != nil || !ok || t.ID != expected.ID || t.Generation != expected.Generation {
		return cmp.Or(err, ErrConflict)
	}
	_, err = l.deliveryAction(ctx, t, "stop", actor, now)
	return err
}

// StopDeliverySession converts foreground Stop only when this Session is the
// exact current responsible Session. A retired Session cannot stop a replacement.
func (l *Ledger) StopDeliverySession(ctx context.Context, botID string, id, now int64) (bool, error) {
	c, err := l.q.GetSession(ctx, id)
	if err != nil || c.BotID != botID {
		return false, err
	}
	t, ok, err := ActiveDeliveryTask(ctx, l.q, id)
	if err != nil || !ok || t.Status != StatusInProgress || t.ResponsibleSessionID.Int64 != id {
		return false, err
	}
	_, err = l.deliveryAction(ctx, t, "stop", Owner, now)
	return err == nil, err
}

// StopDeliverySession converts foreground Stop only when this Session is the
// exact current responsible Session. A retired Session cannot stop a replacement.
func (s *Service) StopDeliverySession(ctx context.Context, botID string, id int64) (handled bool, err error) {
	err = s.write(ctx, func(l *Ledger, now int64) error {
		handled, err = l.StopDeliverySession(ctx, botID, id, now)
		return err
	})
	return handled, err
}
