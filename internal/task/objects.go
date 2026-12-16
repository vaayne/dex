package task

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
)

// ErrObjectConflict means the requested object link does not belong to the Task.
var ErrObjectConflict = errors.New("object does not belong to the task")

// Object identifies one upstream object inside a source namespace.
type Object struct {
	Type string `json:"type"`
	Key  string `json:"key"`
}

// Wait describes a trusted Source event condition for an event Monitor.
type Wait struct {
	Namespace, Type, Revision string
	Object                    Object
	Deadline                  int64
}

func eventKey(value string) bool {
	return value != "" && len(value) <= 512 && strings.TrimSpace(value) == value
}

func validObject(o Object) bool { return eventKey(o.Type) && eventKey(o.Key) }

func linkObject(ctx context.Context, q *sqlc.Queries, botID, taskID, namespace string, object Object) error {
	n, err := q.LinkTaskObject(ctx, sqlc.LinkTaskObjectParams{BotID: botID, TaskID: taskID, Namespace: namespace, ObjectType: object.Type, ObjectKey: object.Key})
	if err == nil && n == 0 {
		return ErrObjectConflict
	}
	return err
}

// Link is an object that a bot tool links to a Task.
type Link struct {
	Namespace string
	Object    Object
	// Name names the object in error messages, for example "PR 7 of repository 10".
	Name string
}

// ValidMonitor checks the exact condition shared by Session and Task monitors.
func (w Wait) ValidMonitor(now int64) bool {
	return eventKey(w.Namespace) && eventKey(w.Type) && validObject(w.Object) && eventKey(w.Revision) &&
		w.Deadline > now && w.Deadline <= now+(7*24*time.Hour).Milliseconds()
}
