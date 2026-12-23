package task

import (
	"context"
	"errors"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// EventEntry is the information needed to add an Event to a Task Timeline.
type EventEntry struct {
	ID, Namespace, Content string
	Objects                []Object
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
