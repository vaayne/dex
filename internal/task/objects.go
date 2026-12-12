package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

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
// An empty revision accepts any revision. Alert sends the responsible Session a decision when the wait resolves.
type Wait struct {
	Namespace, Type, Revision string
	Object                    Object
	AfterAt, Deadline         int64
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
	n, err := q.AddTaskWait(ctx, sqlc.AddTaskWaitParams{BotID: botID, TaskID: taskID, Namespace: wait.Namespace, EventType: wait.Type, ObjectType: wait.Object.Type, ObjectKey: wait.Object.Key, Revision: wait.Revision, AfterAt: wait.AfterAt, Alert: alert, DeadlineAt: sql.NullInt64{Int64: wait.Deadline, Valid: wait.Deadline > 0}})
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

// RegisterWait records a condition on an existing Source object. Only the
// current delivery turn can register it. No command is run by this tool.
func (l *Ledger) RegisterWait(ctx context.Context, actor Actor, origin Origin, t sqlc.Task, wait Wait, now int64) (sqlc.Task, error) {
	if err := authorize(ctx, l.q, actor, origin, t, ActionLinkObject); err != nil {
		return t, err
	}
	if !eventKey(wait.Namespace) || !eventKey(wait.Type) || !validObject(wait.Object) || !eventKey(wait.Revision) ||
		wait.Deadline <= now || wait.Deadline > now+(7*24*time.Hour).Milliseconds() {
		return t, ErrInvalid
	}
	// Source times are strictly positive. A generation-specific negative
	// boundary admits existing observations without colliding with retained
	// wait history when the Owner starts a new generation.
	wait.AfterAt, wait.Alert = -t.Generation, true
	head, err := latestTaskHead(ctx, l.q, wait.Namespace, wait.Object)
	if err != nil {
		return t, err
	}
	if head.Ambiguous != 0 {
		return t, fmt.Errorf("%w: Source reports conflicting current revisions", ErrConflict)
	}
	if head.Revision != "" && head.Revision != wait.Revision {
		return t, fmt.Errorf("%w: Source reports a different current revision", ErrConflict)
	}
	prior, err := l.q.FindEventMonitor(ctx, sqlc.FindEventMonitorParams{TaskID: t.ID, Generation: t.Generation,
		Namespace: wait.Namespace, ObjectType: wait.Object.Type, ObjectKey: wait.Object.Key, EventType: wait.Type})
	if err == nil {
		// Repeated calls cannot extend the deadline or replace the gate's trusted head.
		if prior.Revision != wait.Revision || prior.DeadlineAt.Int64 != wait.Deadline {
			return t, ErrConflict
		}
		return t, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return t, err
	}
	conflict, err := l.q.ConflictingEventMonitorTarget(ctx, sqlc.ConflictingEventMonitorTargetParams{
		TaskID: t.ID, Generation: t.Generation, Namespace: wait.Namespace, ObjectType: wait.Object.Type,
		ObjectKey: wait.Object.Key, Revision: wait.Revision,
	})
	if err != nil {
		return t, err
	}
	if conflict {
		return t, fmt.Errorf("%w: required event monitors must use the same target and revision", ErrConflict)
	}
	if err := addWait(ctx, l.q, t.AssigneeBotID, t.ID, wait); err != nil {
		return t, err
	}
	n, err := resolveObservedWaits(ctx, l.q, t, wait.Namespace, wait.Object, wait.Revision, now)
	if err != nil {
		return t, err
	}
	if len(n) > 0 {
		t, err = l.verifiedMilestone(ctx, t, now)
		if err != nil {
			return t, err
		}
		if err := l.RecordAssociation(ctx, System, t, "Required Source condition was already observed on this revision", now); err != nil {
			return t, err
		}
		return l.q.GetTask(ctx, t.ID)
	}
	if err := l.q.ScheduleTaskWaitCheck(ctx, sqlc.ScheduleTaskWaitCheckParams{ID: t.ID, DeadlineAt: wait.Deadline}); err != nil {
		return t, err
	}
	if err := l.RecordAssociation(ctx, actor, t, "Waiting for "+wait.Type+" on "+wait.Revision, now); err != nil {
		return t, err
	}
	return l.q.GetTask(ctx, t.ID)
}

func latestTaskHead(ctx context.Context, q *sqlc.Queries, namespace string, object Object) (sqlc.LatestTaskHeadRow, error) {
	head, err := q.LatestTaskHead(ctx, sqlc.LatestTaskHeadParams{Namespace: namespace, ObjectType: object.Type, ObjectKey: object.Key})
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return head, err
}

func resolveObservedWaits(ctx context.Context, q *sqlc.Queries, t sqlc.Task, namespace string, object Object, revision string, now int64) ([]int64, error) {
	evidence, err := q.ObservedTaskWaitEvidence(ctx, sqlc.ObservedTaskWaitEvidenceParams{TaskID: t.ID, Generation: t.Generation,
		Namespace: namespace, ObjectType: object.Type, ObjectKey: object.Key, Revision: revision, Now: now})
	if err != nil {
		return nil, err
	}
	var alerts []int64
	for _, e := range evidence {
		waits, err := q.ResolveTaskWaits(ctx, sqlc.ResolveTaskWaitsParams{EventID: sql.NullString{String: e.ID, Valid: true},
			TaskID: t.ID, Namespace: namespace, ObjectType: object.Type, ObjectKey: object.Key, EventType: e.EventType,
			OccurredAt: e.OccurredAt, ReceivedAt: max(now, e.ReceivedAt), EventRevision: revision})
		if err != nil {
			return nil, err
		}
		alerts = append(alerts, waits...)
	}
	return alerts, nil
}
