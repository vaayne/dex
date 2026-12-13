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
	OccurredAt                   int64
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
		if err := l.q.MarkTaskGateEvent(ctx, sqlc.MarkTaskGateEventParams{ID: event.ID, TrustedBotID: sql.NullString{String: event.BotID, Valid: true}}); err != nil {
			return EventRouteResult{}, err
		}
		if event.BotID != "" {
			if err := l.q.MatchSourceMonitors(ctx, sqlc.MatchSourceMonitorsParams{BotID: event.BotID, Now: now}); err != nil {
				return EventRouteResult{}, err
			}
		}
	}
	created := target.ID == "" && event.BotID != "" && len(event.Objects) == 1 && event.CreateTask
	if created {
		target, err = l.createEventTask(ctx, event, now)
		if err != nil {
			return EventRouteResult{}, err
		}
	}
	if target.ID == "" {
		return EventRouteResult{}, nil
	}
	target, err = l.recordExternal(ctx, target, event.Content, event.ID, now)
	if err != nil {
		return EventRouteResult{}, err
	}
	result := EventRouteResult{TaskID: target.ID}
	var alerts int64
	if IsOpenStatus(target.Status) && target.Stopped == 0 && event.ResolveWait {
		for _, object := range event.Objects {
			waits, err := l.q.ResolveTaskWaits(ctx, sqlc.ResolveTaskWaitsParams{
				EventID: sql.NullString{String: event.ID, Valid: true}, TaskID: target.ID, Namespace: event.Namespace,
				ObjectType: object.Type, ObjectKey: object.Key, EventType: event.Type,
				OccurredAt: event.OccurredAt, ReceivedAt: now, EventRevision: event.Revision,
			})
			if err != nil {
				return EventRouteResult{}, err
			}
			result.ResolvedWaits += int64(len(waits))
			for _, alert := range waits {
				alerts += alert
			}
		}
		if result.ResolvedWaits > 0 {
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
	_, err = l.recordExternal(ctx, target, event.Content, event.ID, now)
	return err
}
