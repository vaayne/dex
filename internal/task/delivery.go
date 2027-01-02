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
	if t.Status != StatusInProgress || t.ResponsibleSessionID.Valid {
		return t, nil
	}
	// Clear pending receipts left by older generations before reusing their Session.
	if _, err := l.q.StopSupersededTaskInputs(ctx, sqlc.StopSupersededTaskInputsParams{TaskID: t.ID, Now: sql.NullInt64{Int64: now, Valid: true}}); err != nil {
		return t, err
	}
	// Reuse the earliest linked top-level Session of the current Assignee Bot.
	candidates, err := l.q.ListTaskDeliverySessions(ctx, sqlc.ListTaskDeliverySessionsParams{TaskID: t.ID, BotID: t.AssigneeBotID})
	if err != nil {
		return t, err
	}
	if t.RunnerID == "" {
		w, err := l.initialWorkdir(ctx, t, candidates, sourceID)
		if err != nil {
			return t, err
		}
		t, err = l.q.PinTaskWorkdir(ctx, sqlc.PinTaskWorkdirParams{ID: t.ID, RunnerID: w.RunnerID, Cwd: w.Path})
		if err != nil {
			return t, err
		}
	}
	conv, err := l.reuseDelivery(ctx, t, candidates)
	if err != nil {
		return t, err
	}
	created := conv.ID == 0
	if created {
		conv, err = l.q.CreateDeliverySession(ctx, sqlc.CreateDeliverySessionParams{ProjectID: t.ProjectID, BotID: t.AssigneeBotID, ChannelKey: "chat:" + uuid.NewV7().String(), Title: t.Title, CreatedAt: now, RunnerID: t.RunnerID, Cwd: t.Cwd})
		if err != nil {
			return t, err
		}
		l.sessionsChanged = true
	}
	if created && t.AssigneeBotID == "coordinator" {
		if err := l.q.BindConvertedDelivery(ctx, sqlc.BindConvertedDeliveryParams{Session: conv.ID, Task: t.ID}); err != nil {
			return t, err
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
	_, err = l.queueWake(ctx, t.AssigneeBotID, t, WakeAssigned, now)
	return t, err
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
		"Delivery Session. Use task_read for Task details and task_post for progress notes. Verify the outcome, then call task_update with status in_review and concrete evidence in result. The Owner or Task Owner Main can accept the result. If questions are available and permitted, use ask_user for missing prerequisites or Owner decisions. No implied authorization for external effects.",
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
	if _, err := q.StopSupersededTaskInputs(ctx, sqlc.StopSupersededTaskInputsParams{TaskID: updated.ID, Now: sql.NullInt64{Int64: now, Valid: true}}); err != nil {
		return updated, err
	}
	if err := q.StopQueuedTaskAttention(ctx, sqlc.StopQueuedTaskAttentionParams{Prefix: AttentionWakePrefix(t.ID, t.Generation), Now: nullableTime(now)}); err != nil {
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

func (l *Ledger) effectiveSessionWorkdir(ctx context.Context, t sqlc.Task, c sqlc.Session) (Workdir, error) {
	w := Workdir{RunnerID: "local"}
	if c.RunnerID != "" {
		return Workdir{c.RunnerID, c.Cwd}, nil
	}
	if t.ProjectID.Valid {
		p, err := l.q.GetProject(ctx, t.ProjectID.String)
		if err != nil {
			return w, err
		}
		if p.Workdir.Valid {
			if err := json.Unmarshal([]byte(p.Workdir.String), &w); err != nil {
				return w, err
			}
		}
	}
	w.RunnerID = cmp.Or(w.RunnerID, "local")
	w.Path = cmp.Or(c.Cwd, w.Path)
	return w, nil
}

func (l *Ledger) initialWorkdir(ctx context.Context, t sqlc.Task, candidates []sqlc.Session, sourceID string) (Workdir, error) {
	for _, c := range candidates {
		history, err := l.q.HasTaskDeliveryHistory(ctx, c.ID)
		if err != nil {
			return Workdir{}, err
		}
		if history || c.ExecutionID.Valid || c.RunnerID != "" || c.Cwd != "" {
			return l.effectiveSessionWorkdir(ctx, t, c)
		}
	}
	if !t.ProjectID.Valid && t.Generation == 1 {
		if sourceID == "" {
			id, err := l.q.TaskCreationSource(ctx, t.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return Workdir{}, err
			}
			sourceID = id
		}
		if sourceID != "" {
			prior, err := l.q.TaskGrantSelection(ctx, sqlc.TaskGrantSelectionParams{SourceID: sourceID, BotID: t.AssigneeBotID})
			if err == nil {
				return Workdir{cmp.Or(prior.RunnerID, "local"), prior.Cwd}, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return Workdir{}, err
			}
		}
	}
	return l.effectiveSessionWorkdir(ctx, t, sqlc.Session{})
}

func (l *Ledger) reuseDelivery(ctx context.Context, t sqlc.Task, candidates []sqlc.Session) (sqlc.Session, error) {
	for _, c := range candidates {
		w, err := l.effectiveSessionWorkdir(ctx, t, c)
		if err != nil {
			return c, err
		}
		if w.RunnerID != t.RunnerID {
			continue
		}
		if w.Path == t.Cwd {
			if c.RunnerID != "" || c.ExecutionID.Valid {
				return c, nil
			}
			bound, err := l.q.HasCLIBinding(ctx, c.ID)
			if err != nil || bound {
				return c, err
			}
		} else {
			if c.AbortPending != 0 {
				continue
			}
			n, err := l.q.CountPendingSession(ctx, c.ID)
			if err != nil {
				return c, err
			}
			if n != 0 {
				continue
			}
		}
		return c, l.setLocation(ctx, c, Workdir{t.RunnerID, t.Cwd})
	}
	return sqlc.Session{}, nil
}
