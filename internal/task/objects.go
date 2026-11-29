package task

import (
	"context"
	"errors"
	"strings"

	"github.com/recally-io/dex/internal/db/sqlc"
)

// ErrObjectConflict means the requested object link or wait does not belong to the Task.
var ErrObjectConflict = errors.New("object does not belong to the task")

// Object identifies one upstream object inside a source namespace.
type Object struct {
	Type string `json:"type"`
	Key  string `json:"key"`
}

// Wait matches one type of change on a linked object after a strict time boundary.
// An empty revision accepts any revision. Alert sends Main a Task alert when the wait resolves.
type Wait struct {
	Namespace, Type, Revision string
	Object                    Object
	AfterAt                   int64
	Alert                     bool
}

func eventKey(value string) bool {
	return value != "" && len(value) <= 512 && strings.TrimSpace(value) == value
}

func validObject(o Object) bool { return eventKey(o.Type) && eventKey(o.Key) }

// LinkObject binds an object to one Task. Repeating the binding does not change it.
func (s *Service) LinkObject(ctx context.Context, botID, taskID, namespace string, object Object) error {
	if !eventKey(namespace) || !validObject(object) {
		return ErrInvalid
	}
	return s.write(ctx, func(l *Ledger, now int64) error {
		return bindObject(ctx, l, botID, taskID, namespace, object, nil, now)
	})
}

func linkObject(ctx context.Context, q *sqlc.Queries, botID, taskID, namespace string, object Object) error {
	n, err := q.LinkTaskObject(ctx, sqlc.LinkTaskObjectParams{BotID: botID, TaskID: taskID, Namespace: namespace, ObjectType: object.Type, ObjectKey: object.Key})
	if err == nil && n == 0 {
		return ErrObjectConflict
	}
	return err
}

// AddWait records a condition on an object already linked to an open Task.
func (s *Service) AddWait(ctx context.Context, botID, taskID string, wait Wait) error {
	if !eventKey(wait.Namespace) || !eventKey(wait.Type) || !validObject(wait.Object) || wait.AfterAt <= 0 || len(wait.Revision) > 512 {
		return ErrInvalid
	}
	return s.write(ctx, func(l *Ledger, now int64) error {
		if err := addWait(ctx, l.q, botID, taskID, wait); err != nil {
			return err
		}
		task, err := l.q.GetAssignedTask(ctx, sqlc.GetAssignedTaskParams{ID: taskID, BotID: botID})
		if err != nil {
			return err
		}
		return l.RecordAssociation(ctx, Owner, task, "Wait added for "+wait.Type, now)
	})
}

func addWait(ctx context.Context, q *sqlc.Queries, botID, taskID string, wait Wait) error {
	var alert int64
	if wait.Alert {
		alert = 1
	}
	n, err := q.AddTaskWait(ctx, sqlc.AddTaskWaitParams{BotID: botID, TaskID: taskID, Namespace: wait.Namespace, EventType: wait.Type, ObjectType: wait.Object.Type, ObjectKey: wait.Object.Key, Revision: wait.Revision, AfterAt: wait.AfterAt, Alert: alert})
	if err == nil && n == 0 {
		return ErrObjectConflict
	}
	return err
}

// BindObject saves an object link and its optional initial wait in one transaction.
func (s *Service) BindObject(ctx context.Context, botID, taskID, namespace string, object Object, wait *Wait) error {
	if !eventKey(namespace) || !validObject(object) || wait != nil && (wait.Namespace != namespace || wait.Object != object || !eventKey(wait.Type) || wait.AfterAt <= 0 || len(wait.Revision) > 512) {
		return ErrInvalid
	}
	return s.write(ctx, func(l *Ledger, now int64) error {
		if _, err := l.q.GetAssignedTask(ctx, sqlc.GetAssignedTaskParams{ID: taskID, BotID: botID}); err != nil {
			return err
		}
		return bindObject(ctx, l, botID, taskID, namespace, object, wait, now)
	})
}

func bindObject(ctx context.Context, ledger *Ledger, botID, taskID, namespace string, object Object, wait *Wait, now int64) error {
	q := ledger.q
	bound, err := q.HasTaskObject(ctx, sqlc.HasTaskObjectParams{Namespace: namespace, ObjectType: object.Type, ObjectKey: object.Key})
	if err != nil {
		return err
	}
	if err := linkObject(ctx, q, botID, taskID, namespace, object); err != nil {
		return err
	}
	if wait != nil {
		if err := addWait(ctx, q, botID, taskID, *wait); err != nil {
			return err
		}
	} else if bound != 0 {
		return nil
	}
	task, err := q.GetAssignedTask(ctx, sqlc.GetAssignedTaskParams{ID: taskID, BotID: botID})
	if err != nil {
		return err
	}
	return ledger.RecordAssociation(ctx, Owner, task, "Object linked: "+namespace+"/"+object.Type+"/"+object.Key, now)
}

// Link is an object that a bot tool links to a Task, with an optional wait on it.
type Link struct {
	Namespace string
	Object    Object
	// WaitEvent and WaitRevision add a wait that starts at the call time. An empty WaitEvent adds no wait.
	WaitEvent, WaitRevision string
	Alert                   bool
	// Name names the object in error messages, for example "PR 7 of repository 10".
	Name string
}

// LinkTool is a bot tool that a source adds to link its objects to Tasks. The core adds the
// Task id argument, checks the caller, and writes the link with its replay record.
type LinkTool struct {
	Name, Description string
	// Rules is a paragraph for the system prompt that tells the bot when to use the tool.
	Rules      string
	Properties map[string]any
	Required   []string
	// Parse validates the JSON arguments. Its error tells the model what to fix.
	Parse func(args []byte) (Link, error)
}
