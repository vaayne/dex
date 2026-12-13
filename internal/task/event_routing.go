package task

import (
	"context"
	"database/sql"
	"errors"
	"uuid"

	"github.com/recally-io/dex/internal/db/sqlc"
)

// EventEntry is the information needed to add an Event to a Task Timeline.
type EventEntry struct {
	ID, Namespace, Content string
	Objects                []Object
}

// EventRoute adds the inputs needed to match waits and optionally create a Task.
type EventRoute struct {
	EventEntry
	Type, Revision, BotID, Title string
	OccurredAt, HeadObservedAt   int64
	CreateTask, ResolveWait      bool
}

type EventRouteResult struct {
	TaskID        string
	Conflict      bool
	ResolvedWaits int64
	Alerted       bool
}

// RouteEvent routes a stored Event. The Event row must already exist in this transaction.
func (l *Ledger) RouteEvent(ctx context.Context, event EventRoute, now int64) (EventRouteResult, error) {
	target, conflict, err := findEventTask(ctx, l.q, event.EventEntry)
	if err != nil || conflict {
		return EventRouteResult{Conflict: conflict}, err
	}
	if event.ResolveWait {
		if err := l.q.MarkTaskGateEvent(ctx, event.ID); err != nil {
			return EventRouteResult{}, err
		}
	}
	created := false
	if target.ID == "" && event.BotID != "" && len(event.Objects) == 1 && event.CreateTask {
		target, err = l.createEventTask(ctx, event, now)
		if err != nil {
			return EventRouteResult{}, err
		}
		created = target.ID != ""
	}
	if target.ID == "" {
		return EventRouteResult{}, nil
	}
	applyWaits := IsOpenStatus(target.Status) && target.Stopped == 0 && event.ResolveWait
	var observed sqlc.LatestTaskHeadRow
	var moved bool
	snapshot := event.HeadObservedAt > 0 && len(event.Objects) == 1
	if applyWaits && snapshot {
		object := event.Objects[0]
		observed, err = latestTaskHead(ctx, l.q, event.Namespace, object)
		if err != nil {
			return EventRouteResult{}, err
		}
		if observed.ID == event.ID || observed.Ambiguous != 0 && observed.HeadObservedAt == event.HeadObservedAt {
			n, err := l.q.AdvanceTaskWaitHead(ctx, sqlc.AdvanceTaskWaitHeadParams{TaskID: target.ID, Generation: target.Generation,
				Namespace: event.Namespace, ObjectType: object.Type, ObjectKey: object.Key, Revision: observed.Revision, Ambiguous: observed.Ambiguous})
			if err != nil {
				return EventRouteResult{}, err
			}
			moved = n > 0
		}
	}
	// Mark the existing Source entry only when this event actually moved the target
	// to another revision. Pre-observed results can still resolve the new waits.
	target, err = l.recordExternal(ctx, target, event.Content, event.ID, moved && observed.Ambiguous == 0, now)
	if err != nil {
		return EventRouteResult{}, err
	}
	result := EventRouteResult{TaskID: target.ID}
	var alerts int64
	if moved {
		target, err = l.invalidateHeadVerification(ctx, target, now)
		if err != nil {
			return EventRouteResult{}, err
		}
		alerts++ // A changed target matters even before new evidence arrives.
	}
	if applyWaits {
		for _, object := range event.Objects {
			head := observed
			if !snapshot {
				head, err = latestTaskHead(ctx, l.q, event.Namespace, object)
				if err != nil {
					return EventRouteResult{}, err
				}
			}
			if head.Ambiguous != 0 {
				continue // A later authoritative observation must break the tie.
			}
			waits, err := l.q.ResolveTaskWaits(ctx, sqlc.ResolveTaskWaitsParams{
				EventID: sql.NullString{String: event.ID, Valid: true}, TaskID: target.ID, Namespace: event.Namespace,
				ObjectType: object.Type, ObjectKey: object.Key, EventType: event.Type,
				OccurredAt: event.OccurredAt, ReceivedAt: now, EventRevision: event.Revision,
			})
			if err != nil {
				return EventRouteResult{}, err
			}
			if head.ID == event.ID {
				prior, err := resolveObservedWaits(ctx, l.q, target, event.Namespace, object, event.Revision, now)
				if err != nil {
					return EventRouteResult{}, err
				}
				waits = append(waits, prior...)
			}
			result.ResolvedWaits += int64(len(waits))
			for _, alert := range waits {
				alerts += alert
			}
		}
		if result.ResolvedWaits > 0 || alerts > 0 {
			target, err = l.verifiedMilestone(ctx, target, now)
			if err != nil {
				return EventRouteResult{}, err
			}
		}
	}

	var reason string
	switch {
	case created:
		reason = WakeAssigned
	case alerts > 0:
		reason = WakeGateUnblocked
	}
	if reason != "" {
		result.Alerted, err = l.queueDecision(ctx, target.AssigneeBotID, target, WakeItem{Reason: reason, CauseID: "source:" + event.ID}, now)
		if err != nil {
			return EventRouteResult{}, err
		}
	}
	return result, nil
}

func (l *Ledger) invalidateHeadVerification(ctx context.Context, t sqlc.Task, now int64) (sqlc.Task, error) {
	t, err := l.q.ResetTaskVerification(ctx, t.ID)
	if err != nil || t.Status != StatusInReview {
		return t, err
	}
	if err := l.retireReview(ctx, t, now); err != nil {
		return t, err
	}
	return l.changeStatus(ctx, System, t, StatusInProgress, now)
}

func (l *Ledger) createEventTask(ctx context.Context, event EventRoute, now int64) (sqlc.Task, error) {
	object := event.Objects[0]
	// A link to a closed Task still owns the reference. Do not take it over.
	bound, err := l.q.HasTaskObject(ctx, sqlc.HasTaskObjectParams{Namespace: event.Namespace, ObjectType: object.Type, ObjectKey: object.Key})
	if err != nil || bound != 0 {
		return sqlc.Task{}, err
	}
	target, err := l.createProjection(ctx, sqlc.CreateTaskParams{ID: uuid.NewV7().String(), BotID: event.BotID, Title: event.Title, At: now,
		Status: StatusReady, CreatorKind: CreatorSource, CreatorID: event.Namespace})
	if errors.Is(err, sql.ErrNoRows) {
		return sqlc.Task{}, nil
	}
	if err != nil {
		return sqlc.Task{}, err
	}
	return target, linkObject(ctx, l.q, event.BotID, target.ID, event.Namespace, object)
}

func findEventTask(ctx context.Context, q *sqlc.Queries, event EventEntry) (sqlc.Task, bool, error) {
	var target sqlc.Task
	for _, object := range event.Objects {
		match, err := q.FindTaskByObject(ctx, sqlc.FindTaskByObjectParams{Namespace: event.Namespace, ObjectType: object.Type, ObjectKey: object.Key})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return sqlc.Task{}, false, err
		}
		if target.ID != "" && target.ID != match.ID {
			return sqlc.Task{}, true, nil
		}
		target = match
	}
	return target, false, nil
}

// AttachEvent adds a past Event and links its free objects. It does not apply waits or wakes.
func (l *Ledger) AttachEvent(ctx context.Context, botID, taskID string, event EventEntry, now int64) error {
	target, err := l.q.GetAssignedTask(ctx, sqlc.GetAssignedTaskParams{ID: taskID, BotID: botID})
	if err != nil {
		return err
	}
	if !IsOpenStatus(target.Status) {
		return ErrInvalid
	}
	for _, object := range event.Objects {
		if err := linkObject(ctx, l.q, botID, taskID, event.Namespace, object); err != nil && !errors.Is(err, ErrObjectConflict) {
			return err
		}
	}
	_, err = l.recordExternal(ctx, target, event.Content, event.ID, false, now)
	return err
}
