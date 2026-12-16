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
	WakeTimelineEntry      = "timeline_entry"
	WakeExecutionFailed    = "execution_failed"
	WakeExecutionCompleted = "execution_completed"
	WakeExecutionStale     = "execution_stale"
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

// FilterDecision checks the live scope in the admission writer.
func FilterDecision(ctx context.Context, q *sqlc.Queries, wake sqlc.Submission) (WakePayload, bool, error) {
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
	payload.Items = slices.DeleteFunc(payload.Items, func(item WakeItem) bool {
		return item.TaskKey != FormatKey(t.Number)
	})
	return payload, len(payload.Items) != before, nil
}

// queueWake coalesces decisions only in the Task's current dedicated Session.
func (l *Ledger) queueWake(ctx context.Context, botID string, task sqlc.Task, reason string, now int64) (bool, error) {
	item := WakeItem{Reason: reason}
	if reason == WakeAssigned {
		item.Output = "Start delivery for this Task. Read the Timeline with task_read first. You cannot set status to done; when verified, call task_update with status=\"in_review\" and concrete evidence in result. If blocked on missing prerequisites or an Owner decision, call ask_user naming the missing prerequisites."
	}
	return l.queueDecision(ctx, botID, task, item, "reject", now)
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
	queued, err := l.queueDecision(ctx, t.AssigneeBotID, t, item, "reject", now)
	if !queued || err != nil {
		return 0, err
	}
	return t.ResponsibleSessionID.Int64, nil
}

func (l *Ledger) queueDecision(ctx context.Context, botID string, task sqlc.Task, item WakeItem, whenBusy string, now int64) (bool, error) {
	q := l.q
	target := task.ResponsibleSessionID.Int64
	if task.Status != StatusInProgress || botID != task.AssigneeBotID || target == 0 {
		return false, nil
	}
	if whenBusy == "" {
		whenBusy = "reject"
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
		id, err := insertTaskWake(ctx, q, target, string(payload), whenBusy, now)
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
		if err := q.UpdateUnadmittedTaskWake(ctx, sqlc.UpdateUnadmittedTaskWakeParams{ID: pending.ID, Content: string(content), WhenBusy: whenBusy}); err != nil {
			return false, err
		}
		if _, err := TouchProgress(ctx, q, task, now); err != nil {
			return false, err
		}
	}
	if !slices.Contains(l.wakeSessions, target) {
		l.wakeSessions = append(l.wakeSessions, target)
	}
	return true, nil
}

func insertTaskWake(ctx context.Context, q *sqlc.Queries, target int64, content, whenBusy string, now int64) (string, error) {
	id := "task-wake:" + uuid.NewV7().String()
	return id, q.CreateTaskWake(ctx, sqlc.CreateTaskWakeParams{ID: id, SessionID: target, Content: content, WhenBusy: whenBusy, CreatedAt: now})
}
