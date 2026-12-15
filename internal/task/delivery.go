package task

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"
	"time"
	"uuid"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
)

const (
	checkDelay          = 20 * time.Minute
	executionStallDelay = 2 * time.Hour
	attentionResumeMeta = `{"status":"in_progress","resume":"attention"}`
)

// DeliveryTask returns the Task whose responsible Session is the Session or
// one of its ancestors. Links are history and never give this scope.
func DeliveryTask(ctx context.Context, q *sqlc.Queries, sessionID int64) (sqlc.Task, bool, error) {
	t, err := q.SessionDeliveryTask(ctx, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return t, false, nil
	}
	return t, err == nil, err
}

// ActiveDeliveryTask returns the Task whose responsible Session is the Session
// or one of its ancestors, only while that Task is actively in progress.
func ActiveDeliveryTask(ctx context.Context, q *sqlc.Queries, sessionID int64) (sqlc.Task, bool, error) {
	t, ok, err := DeliveryTask(ctx, q, sessionID)
	if err != nil || !ok || t.Status != StatusInProgress {
		return sqlc.Task{}, false, err
	}
	return t, true, nil
}

// BindInput associates the new receipt with the current generation of the
// delivery of its Session in the writer.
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
	if err == nil && n != 1 {
		err = ErrConflict
	}
	return err
}

func (l *Ledger) startDelivery(ctx context.Context, t sqlc.Task, now int64) (sqlc.Task, error) {
	return l.startDeliveryFrom(ctx, t, "", now)
}

func (l *Ledger) startDeliveryFrom(ctx context.Context, t sqlc.Task, sourceID string, now int64) (sqlc.Task, error) {
	if t.Status != StatusInProgress || t.ResponsibleSessionID.Valid {
		return t, nil
	}
	// The responsible Session is the only relation to the Task. Its key is a plain chat key.
	conv, err := l.q.EnsureSession(ctx, sqlc.EnsureSessionParams{
		BotID: t.AssigneeBotID, ChannelKey: "chat:" + uuid.NewV7().String(),
		Title: t.Title, CreatedAt: now,
	})
	if err != nil {
		return t, err
	}
	if t.Generation == 1 && sourceID == "" {
		sourceID, err = l.q.TaskCreationSource(ctx, t.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return t, err
		}
	}
	if t.Generation == 1 && sourceID != "" {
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
		"Task-local decisions and evidence only. No implied authorization for external effects.",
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
	if err := l.clearProgress(ctx, t); err != nil {
		return updated, err
	}

	at := sql.NullInt64{Int64: now, Valid: true}
	if err := q.CloseScopedTaskWaits(ctx, sqlc.CloseScopedTaskWaitsParams{ID: t.ID, Generation: t.Generation, At: at}); err != nil {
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

func (l *Ledger) deliveryAction(ctx context.Context, t sqlc.Task, action string, now int64) (sqlc.Task, error) {
	stop := action == "stop"
	if stop && t.Status == StatusReady && !t.ResponsibleSessionID.Valid {
		return t, nil
	}
	if !IsOpenStatus(t.Status) {
		return t, ErrConflict
	}
	status, note := StatusReady, "Task stopped"
	switch action {
	case "stop":
	case "resume":
		if t.Status != StatusReady && (t.Status != StatusInProgress || !needsAttention(t)) {
			return t, ErrConflict
		}
		status, note = StatusInProgress, "Task resumed"
	default:
		return t, ErrInvalid
	}
	updated, err := l.fenceDelivery(ctx, t, now)
	if err != nil {
		return updated, err
	}
	updated, _, err = l.append(ctx, Owner, updated, status, updated.Title,
		sqlc.InsertTaskEntryParams{Kind: KindStatus, MetaJson: statusMeta(status), Content: note, CreatedAt: now})
	if err != nil || stop {
		return updated, err
	}
	return l.startDelivery(ctx, updated, now)
}

// ResumeFromAttention lets the Assignee Bot's Main session restart a stalled or
// failed delivery once per milestone during its bound attention wake turn.
func (l *Ledger) ResumeFromAttention(ctx context.Context, actor Actor, source string, t sqlc.Task, note string, now int64) (sqlc.Task, error) {
	allowed, err := CanResumeAttention(ctx, l.q, actor, source, t)
	if err != nil {
		return t, err
	}
	if !allowed {
		return t, ErrForbidden
	}
	content := "Task resumed by Main"
	if strings.TrimSpace(note) != "" {
		content, err = Content(note)
		if err != nil {
			return t, ErrInvalid
		}
	}
	updated, err := l.fenceDelivery(ctx, t, now)
	if err != nil {
		return updated, err
	}
	updated, _, err = l.append(ctx, actor, updated, StatusInProgress, updated.Title,
		sqlc.InsertTaskEntryParams{Kind: KindStatus, MetaJson: attentionResumeMeta, Content: content, CreatedAt: now})
	if err != nil {
		return updated, err
	}
	return l.startDelivery(ctx, updated, now)
}

// StopDeliverySession converts foreground Stop only when this Session is the
// exact current responsible Session. A retired Session cannot stop a replacement.
func (l *Ledger) StopDeliverySession(ctx context.Context, botID string, id, now int64) (bool, error) {
	c, err := l.q.GetSession(ctx, id)
	if err != nil || c.BotID != botID {
		return false, err
	}
	t, ok, err := ActiveDeliveryTask(ctx, l.q, id)
	if err != nil || !ok || t.ResponsibleSessionID.Int64 != id {
		return false, err
	}
	_, err = l.deliveryAction(ctx, t, "stop", now)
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
