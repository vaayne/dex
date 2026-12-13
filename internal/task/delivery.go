package task

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
)

const (
	RoleDelivery = "delivery"
	RoleWorker   = "worker"
	RoleReview   = "review"
	checkDelay   = 20 * time.Minute
)

// ScopeSession reserves a Session, even after the Task ends. Historical links are not scope.
func ScopeSession(ctx context.Context, q *sqlc.Queries, sessionID int64, t sqlc.Task, role string) error {
	seq := int64(0)
	if role == RoleReview {
		seq = t.ReviewSeq
	}
	n, err := q.ScopeTaskSession(ctx, sqlc.ScopeTaskSessionParams{
		SessionID: sessionID, TaskID: sql.NullString{String: t.ID, Valid: true},
		Generation: t.Generation, Role: role, ReviewSeq: seq,
	})
	if err == nil && n != 1 {
		err = ErrConflict
	}
	return err
}

// BindInput associates the new receipt with the Session's current scope in the writer.
func BindInput(ctx context.Context, q *sqlc.Queries, id string) error {
	n, err := q.BindScopedTaskInput(ctx, id)
	if err == nil && n != 1 {
		err = ErrConflict
	}
	return err
}

func (l *Ledger) startDelivery(ctx context.Context, t sqlc.Task, now int64) (sqlc.Task, error) {
	if t.Status != StatusInProgress || t.Stopped != 0 || t.ResponsibleSessionID.Valid {
		return t, nil
	}
	conv, err := l.q.EnsureSession(ctx, sqlc.EnsureSessionParams{
		BotID: t.AssigneeBotID, ChannelKey: fmt.Sprintf("chat:task:%s:%d", t.ID, t.Generation),
		Title: t.Title, CreatedAt: now,
	})
	if err != nil {
		return t, err
	}
	if sourceID, ok := strings.CutPrefix(t.OwnerGrantRef, "submission:"); ok && t.Generation == 1 {
		prior, err := l.q.TaskGrantSelection(ctx, sqlc.TaskGrantSelectionParams{SourceID: sourceID, BotID: conv.BotID})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return t, err
		}
		if err == nil {
			if _, err := l.q.SetSessionRunner(ctx, sqlc.SetSessionRunnerParams{ID: conv.ID, BotID: conv.BotID, RunnerID: prior.RunnerID}); err != nil {
				return t, err
			}
			if err := l.q.SetSessionCwd(ctx, sqlc.SetSessionCwdParams{ID: conv.ID, BotID: conv.BotID, Cwd: prior.Cwd}); err != nil {
				return t, err
			}
		}
	}

	if err := ScopeSession(ctx, l.q, conv.ID, t, RoleDelivery); err != nil {
		return t, err
	}
	t, err = l.q.SetTaskResponsibility(ctx, sqlc.SetTaskResponsibilityParams{
		SessionID: sql.NullInt64{Int64: conv.ID, Valid: true}, ID: t.ID,
		At: now, NextCheckAt: sql.NullInt64{Int64: now + checkDelay.Milliseconds(), Valid: true},
	})
	if err != nil {
		return t, err
	}
	_, err = l.queueWake(ctx, t.AssigneeBotID, t, WakeAssigned, now)
	return t, err
}

func (l *Ledger) reviewTarget(ctx context.Context, t sqlc.Task, now int64) (int64, error) {
	conv, err := l.q.EnsureSession(ctx, sqlc.EnsureSessionParams{
		BotID: t.ReviewerID, ChannelKey: fmt.Sprintf("chat:task:%s:%d:review:%d", t.ID, t.Generation, t.ReviewSeq),
		Title: "Review: " + t.Title, CreatedAt: now,
	})
	if err != nil {
		return 0, err
	}
	if conv.ScopeRole == "" {
		err = ScopeSession(ctx, l.q, conv.ID, t, RoleReview)
	}
	return conv.ID, err
}

// DecisionContext is bounded control context, not a grant. It excludes Source text and evidence bodies.
func DecisionContext(ctx context.Context, q *sqlc.Queries, t sqlc.Task, role string) (string, error) {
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
		Title, Key, ID, Role, Goal, Criteria, Limits, Result, CheckedRevision string
		Revision, ReviewSeq                                                   int64
		Blockers                                                              []Blocker
	}{title, FormatKey(t.Number), t.ID, role, goal, t.AcceptanceCriteria,
		"Task-local decisions and evidence only. No implied authorization for external effects.",
		t.AcceptanceResult, t.CheckedRevision, t.Revision, t.ReviewSeq, blockers[:min(len(blockers), 16)]}
	for _, text := range []*string{&brief.Goal, &brief.Criteria, &brief.Result} {
		r := []rune(*text)
		*text = string(r[:min(len(r), 2000)])
	}
	data, err := json.Marshal(brief)
	return string(data), err
}

// fenceDelivery invalidates the old generation before cancellation can reach
// a Runner. The dispatcher reconciles only these recorded Session IDs.
func (l *Ledger) fenceDelivery(ctx context.Context, t sqlc.Task, stopped bool, now int64) (sqlc.Task, error) {
	q := l.q
	reason := ""
	stop := int64(0)
	if stopped {
		reason, stop = "stopped", 1
	}
	updated, err := q.FenceTaskScope(ctx, sqlc.FenceTaskScopeParams{ID: t.ID, Stopped: stop, Reason: reason})
	if err != nil {
		return updated, err
	}
	if err := l.clearProgress(ctx, t); err != nil {
		return updated, err
	}

	at := sql.NullInt64{Int64: now, Valid: true}
	if err := q.CloseScopedTaskWaits(ctx, sqlc.CloseScopedTaskWaitsParams{ID: t.ID, Generation: t.Generation, At: at}); err != nil {
		return updated, err
	}
	if err := q.RevokeScopedTaskTokens(ctx, sqlc.RevokeScopedTaskTokensParams{ID: t.ID, At: at}); err != nil {
		return updated, err
	}
	if err := q.StaleScopedExternalRuns(ctx, sqlc.StaleScopedExternalRunsParams{ID: t.ID, At: at}); err != nil {
		return updated, err
	}
	ids, err := q.ListTaskScopeSessions(ctx, sqlc.ListTaskScopeSessionsParams{TaskID: sql.NullString{String: t.ID, Valid: true}, Generation: t.Generation})
	if err != nil {
		return updated, err
	}
	return updated, l.retireSessions(ctx, ids, now)
}

func (l *Ledger) retireReview(ctx context.Context, t sqlc.Task, now int64) error {
	ids, err := l.q.ListCurrentReviewSessions(ctx, sqlc.ListCurrentReviewSessionsParams{
		TaskID: sql.NullString{String: t.ID, Valid: true}, Generation: t.Generation, ReviewSeq: t.ReviewSeq,
	})
	if err != nil {
		return err
	}
	return l.retireSessions(ctx, ids, now)
}

func (l *Ledger) retireSessions(ctx context.Context, ids []int64, now int64) error {
	q := l.q
	at := sql.NullInt64{Int64: now, Valid: true}
	for _, id := range ids {
		if err := q.RequestExecutionAbort(ctx, id); err != nil {
			return err
		}
		if err := q.DismissQuestions(ctx, sqlc.DismissQuestionsParams{SessionID: id, Now: at}); err != nil {
			return err
		}
		if _, err := q.CancelMonitorsBySession(ctx, sqlc.CancelMonitorsBySessionParams{SessionID: id, UpdatedAt: now}); err != nil {
			return err
		}
		l.wakeSessions = append(l.wakeSessions, id)
	}
	return nil
}

func (l *Ledger) deliveryAction(ctx context.Context, t sqlc.Task, action string, now int64) (sqlc.Task, error) {
	stop := action == "stop"
	if stop && t.Stopped != 0 {
		return t, nil
	}
	if !IsOpenStatus(t.Status) {
		return t, ErrConflict
	}
	status, note := t.Status, "Task stopped"
	switch action {
	case "stop":
	case "resume":
		if t.Stopped == 0 && !needsAttention(t) {
			return t, ErrConflict
		}
		status, note = StatusInProgress, "Task resumed"
	default:
		return t, ErrInvalid
	}
	updated, err := l.fenceDelivery(ctx, t, stop, now)
	if err != nil {
		return updated, err
	}
	updated, _, err = l.append(ctx, Owner, updated, status, updated.Title, 0,
		sqlc.InsertTaskEntryParams{Kind: KindStatus, Content: note, CreatedAt: now})
	if err != nil || stop {
		return updated, err
	}
	return l.startDelivery(ctx, updated, now)
}

// StopDeliverySession converts foreground Stop only when this Session is the
// exact current responsible Session. A retired Session cannot stop a replacement.
func (s *Service) StopDeliverySession(ctx context.Context, botID string, id int64) (handled bool, err error) {
	err = s.write(ctx, func(l *Ledger, now int64) error {
		c, err := l.q.GetSession(ctx, id)
		if err != nil || c.BotID != botID || c.ScopeRole != RoleDelivery || !c.ScopeTaskID.Valid {
			return err
		}
		t, err := l.q.GetTask(ctx, c.ScopeTaskID.String)
		if err != nil || t.ResponsibleSessionID.Int64 != id || t.Generation != c.ScopeGeneration || !IsOpenStatus(t.Status) {
			return err
		}
		handled = true
		_, err = l.deliveryAction(ctx, t, "stop", now)
		return err
	})
	return handled, err
}
