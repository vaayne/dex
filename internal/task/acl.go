package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
)

// Actor is the authenticated identity, separate from the source of the run input.
type Actor struct {
	kind      string
	botID     string
	child     bool
	sessionID int64
	sourceID  string
	scoped    bool
}

var (
	Owner  = Actor{kind: ActorOwner}
	Source = Actor{kind: ActorExternal}
	System = Actor{kind: ActorSystem}
)

// Bot identifies the assignee independently of its default conversation.
func Bot(botID string) Actor { return Actor{kind: ActorBot, botID: botID} }

// BotForInput preserves the exact source for transaction-local authorization.
// Main and ordinary conversations have the same Board policy. A Session in a
// Task delivery is scoped to that delivery.
func BotForInput(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, src sqlc.Submission) (Actor, error) {
	_, scoped, err := DeliveryTask(ctx, q, conv.ID)
	return Actor{kind: ActorBot, botID: conv.BotID, sessionID: conv.ID, sourceID: src.ID,
		child: conv.ParentID.Valid, scoped: scoped}, err
}

// Action names a Board capability tier.
type Action string

const (
	ActionCreate     Action = "create"      // Create a top-level Task (Owner or unscoped Bot on user turn).
	ActionEdit       Action = "edit"        // Post entry or rename (Owner, delivery Session, or assignee on live user turn).
	ActionStart      Action = "start"       // Move Backlog/Ready/InProgress (unscoped assignee only when unreserved).
	ActionLinkObject Action = "link_object" // Link external object (delivery Session, or assignee on unreserved gen-1 Task).
	ActionDeliver    Action = "deliver"     // Link child Session, submit review, or complete (Owner or delivery Session).
	ActionSplit      Action = "split"       // Split into subtasks (Owner or delivery Session, requires authorized root).
	ActionCancel     Action = "cancel"      // Cancel an open Task (Owner, its delivery Session, or assignee when no responsible Session holds it).
	ActionReopen     Action = "reopen"      // Move a done or cancelled Task to Ready (Owner, or assignee on a live user turn).
	ActionOwner      Action = "owner"       // Review decision only (Owner only).
)

func (a Actor) isBot() bool { return a.kind == ActorBot && a.botID != "" }

func (a Actor) isAssignee(task sqlc.Task) bool {
	return a.isBot() && a.botID == task.AssigneeBotID
}

func (a Actor) bound(ctx context.Context, q *sqlc.Queries, taskID string) (bool, error) {
	if !a.isBot() || !a.scoped || a.child || a.sourceID == "" {
		return false, nil
	}
	t, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: a.sourceID, SessionID: a.sessionID})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return t.ID == taskID, err
}

func CanRead(ctx context.Context, q *sqlc.Queries, actor Actor, task sqlc.Task) (bool, error) {
	if actor.kind == ActorOwner || !actor.scoped && !actor.child && actor.isAssignee(task) {
		return true, nil
	}
	return actor.bound(ctx, q, task.ID)
}

// CanWrite checks role and the source of the run input inside the transaction
// that applies the action. Event routing uses the configured Source rule
// instead of the general creation path.
func CanWrite(ctx context.Context, q *sqlc.Queries, actor Actor, source string, task sqlc.Task, action Action) (bool, error) {
	user := source == db.SourceUser
	if actor.kind == ActorOwner {
		return user && (action != ActionSplit || task.AuthorizedByRootID.Valid), nil
	}
	if !actor.isBot() || actor.child {
		return false, nil
	}
	if action == ActionCreate {
		return user && !actor.scoped, nil
	}
	if !actor.scoped {
		if !user || !actor.isAssignee(task) || task.Stopped != 0 {
			return false, nil
		}
		if action == ActionReopen {
			// transition() allows a reopen only from done or cancelled.
			return actor.directUser(ctx, q)
		}
		if !IsOpenStatus(task.Status) {
			return false, nil
		}
		if action == ActionCancel {
			// While a responsible Session holds the Task, only that Session or the Owner can cancel it.
			if task.ResponsibleSessionID.Valid {
				return false, nil
			}
			return actor.directUser(ctx, q)
		}
		unreserved := !task.ResponsibleSessionID.Valid && (task.Status == StatusBacklog || task.Status == StatusReady)
		if action == ActionEdit || unreserved && (action == ActionStart || action == ActionLinkObject && task.Generation == 1) {
			return actor.directUser(ctx, q)
		}
		return false, nil
	}
	if source != db.SourceUser && source != db.SourceTask && source != db.SourceChild {
		return false, nil
	}
	bound, err := actor.bound(ctx, q, task.ID)
	if err != nil || !bound {
		return false, err
	}
	switch action {
	case ActionEdit, ActionStart, ActionLinkObject, ActionDeliver, ActionCancel:
		return true, nil
	case ActionSplit:
		return task.AuthorizedByRootID.Valid, nil
	case ActionOwner, ActionCreate, ActionReopen:
		return false, nil
	}
	return false, nil
}

func (a Actor) directUser(ctx context.Context, q *sqlc.Queries) (bool, error) {
	if a.sourceID == "" {
		return false, nil
	}
	source, err := q.GetSubmission(ctx, a.sourceID)
	if err != nil {
		return false, err
	}
	return source.SessionID == a.sessionID && source.Source == db.SourceUser &&
		source.Status == "pending" && source.StopRequested == 0 && source.ChannelRevoked == 0, nil
}

// AuthorizeSessionLink checks both the Task and the parent of the Session to link.
// The child can belong to another Bot; its parent still controls the link.
func AuthorizeSessionLink(ctx context.Context, q *sqlc.Queries, actor Actor, source string, task sqlc.Task, sessionID int64) error {
	if err := authorize(ctx, q, actor, source, task, ActionDeliver); err != nil {
		return err
	}
	if actor.kind == ActorOwner {
		return nil
	}
	notChild := fmt.Errorf("%w: session %d is not a child session of this conversation", ErrForbidden, sessionID)
	child, err := q.GetSession(ctx, sessionID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !child.ParentID.Valid {
		return notChild
	}
	if err != nil {
		return err
	}
	parent, err := q.GetSession(ctx, child.ParentID.Int64)
	if err != nil {
		return err
	}
	if parent.ID != actor.sessionID || parent.BotID != actor.botID {
		return notChild
	}
	return nil
}

func authorize(ctx context.Context, q *sqlc.Queries, actor Actor, source string, task sqlc.Task, action Action) error {
	ok, err := CanWrite(ctx, q, actor, source, task, action)
	if err == nil && !ok {
		return ErrForbidden
	}
	return err
}
