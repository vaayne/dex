package task

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"slices"
	"uuid"

	"github.com/recally-io/dex/internal/db/sqlc"
)

const (
	WakeProcessEnded       = "process_ended"
	WakeMonitorEnded       = "monitor_ended"
	WakeAssigned           = "assigned"
	WakeReviewRequested    = "review_requested"
	WakeChangesRequested   = "changes_requested"
	WakeGateUnblocked      = "gate_unblocked"
	WakeDependencyChanged  = "dependency_changed"
	WakeExecutionFailed    = "execution_failed"
	WakeExecutionCompleted = "execution_completed"
	WakeExecutionStale     = "execution_stale"
	WakeQuestionAnswered   = "question_answered"
	WakeUnattended         = "unattended"
)

type WakeItem struct {
	TaskKey string `json:"taskKey"`
	Reason  string `json:"reason"`
	CauseID string `json:"causeId,omitempty"`
	Output  string `json:"output,omitempty"`
}

type WakePayload struct {
	HighWaterEntryID int64      `json:"highWaterEntryId"`
	Items            []WakeItem `json:"items"`
}

// FilterDecision checks the live scope and any competing work in the admission writer.
func FilterDecision(ctx context.Context, q *sqlc.Queries, wake sqlc.Submission, now int64) (WakePayload, bool, error) {
	var payload WakePayload
	t, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: wake.ID, SessionID: wake.SessionID})
	if errors.Is(err, sql.ErrNoRows) {
		return payload, true, nil
	}
	if err != nil {
		return payload, false, err
	}
	if err := json.Unmarshal([]byte(wake.Content), &payload); err != nil {
		return payload, false, err
	}
	before := len(payload.Items)
	work, err := InspectWork(ctx, q, t, wake.ID, now)
	if err != nil {
		return payload, false, err
	}
	payload.Items = slices.DeleteFunc(payload.Items, func(item WakeItem) bool {
		return item.TaskKey != FormatKey(t.Number) || item.Reason == WakeUnattended &&
			(work.live() || len(work.Blockers) > 0 || t.AttentionReason != "" && t.AttentionReason != "delayed")
	})
	return payload, len(payload.Items) != before, nil
}

// queueWake coalesces decisions only in the Task's current dedicated Session.
func (l *Ledger) queueWake(ctx context.Context, botID string, task sqlc.Task, reason string, now int64) (bool, error) {
	return l.queueDecision(ctx, botID, task, WakeItem{Reason: reason}, now)
}

// QueueTerminal routes a stable producer fact without giving the producer the
// responsible Session's authority. A retired receipt can never queue a decision.
func (l *Ledger) QueueTerminal(ctx context.Context, source string, item WakeItem, now int64) (int64, error) {
	t, err := l.q.TaskForScopedReceipt(ctx, source)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	queued, err := l.queueDecision(ctx, t.AssigneeBotID, t, item, now)
	if !queued || err != nil {
		return 0, err
	}
	return t.ResponsibleSessionID.Int64, nil
}

func (l *Ledger) queueDecision(ctx context.Context, botID string, task sqlc.Task, item WakeItem, now int64) (bool, error) {
	q := l.q
	if task.Stopped != 0 {
		return false, nil
	}
	target := task.ResponsibleSessionID.Int64
	if item.Reason == WakeReviewRequested && task.Status == StatusInReview && task.ReviewerKind == ActorBot && botID == task.ReviewerID {
		var err error
		target, err = l.reviewTarget(ctx, task, now)
		if err != nil {
			return false, err
		}
	} else if task.Status != StatusInProgress || botID != task.AssigneeBotID || target == 0 {
		return false, nil
	}

	item.TaskKey = FormatKey(task.Number)
	var entryID int64
	if n := len(l.entryIDs); n > 0 {
		entryID = l.entryIDs[n-1]
	}
	pending, err := q.GetUnadmittedTaskWake(ctx, target)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		payload, err := json.Marshal(WakePayload{HighWaterEntryID: entryID, Items: []WakeItem{item}})
		if err != nil {
			return false, err
		}
		id, err := insertTaskWake(ctx, q, target, string(payload), now)
		if err != nil {
			return false, err
		}
		if err := BindInput(ctx, q, id); err != nil {
			return false, err
		}
	case err != nil:
		return false, err
	default:
		var payload WakePayload
		if err := json.Unmarshal([]byte(pending.Content), &payload); err != nil {
			return false, err
		}
		payload.HighWaterEntryID = max(payload.HighWaterEntryID, entryID)
		if !slices.ContainsFunc(payload.Items, func(prior WakeItem) bool {
			return prior.CauseID == item.CauseID && prior.Reason == item.Reason
		}) {
			payload.Items = append(payload.Items, item)
		}
		content, err := json.Marshal(payload)
		if err != nil {
			return false, err
		}
		if err := q.UpdateUnadmittedTaskWake(ctx, sqlc.UpdateUnadmittedTaskWakeParams{ID: pending.ID, Content: string(content)}); err != nil {
			return false, err
		}
	}
	if !slices.Contains(l.wakeSessions, target) {
		l.wakeSessions = append(l.wakeSessions, target)
	}
	return true, nil
}

func insertTaskWake(ctx context.Context, q *sqlc.Queries, target int64, content string, now int64) (string, error) {
	id := "task-wake:" + uuid.NewV7().String()
	return id, q.CreateTaskWake(ctx, sqlc.CreateTaskWakeParams{ID: id, SessionID: target, Content: content, CreatedAt: now})
}

// RequeueTaskWake copies the latest stored payload after admission frees the slot.
// The caller must pass the latest source row and use the same write transaction.
func RequeueTaskWake(ctx context.Context, q *sqlc.Queries, source sqlc.Submission, now int64) error {
	id, err := insertTaskWake(ctx, q, source.SessionID, source.Content, now)
	if err != nil {
		return err
	}
	return q.CopyTaskWakeAssociation(ctx, sqlc.CopyTaskWakeAssociationParams{NewSubmissionID: id, SourceSubmissionID: source.ID})
}
