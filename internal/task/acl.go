package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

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
	_, scoped, err := ActiveDeliveryTask(ctx, q, conv.ID)
	return Actor{kind: ActorBot, botID: conv.BotID, sessionID: conv.ID, sourceID: src.ID,
		child: conv.ParentID.Valid, scoped: scoped}, err
}

// Scoped reports whether the Actor is running inside a Task delivery Session.
func (a Actor) Scoped() bool { return a.scoped }

// Action names a Board capability tier.
type Action string

const (
	ActionCreate     Action = "create"      // Create a top-level Task (Owner or unscoped Bot on user turn).
	ActionEdit       Action = "edit"        // Post entry or rename (Owner, delivery Session, or assignee on live user turn).
	ActionStart      Action = "start"       // Move Backlog/Ready/InProgress (unscoped assignee only when unreserved).
	ActionLinkObject Action = "link_object" // Link external object (delivery Session, or assignee on unreserved gen-1 Task).
	ActionDeliver    Action = "deliver"     // Link child Session, submit review, or complete (Owner or delivery Session).
	ActionSplit      Action = "split"       // Split into subtasks (Owner or delivery Session, requires authorized root).
	ActionCancel     Action = "cancel"      // Cancel an open Task (Owner, its delivery Session, or assignee on a direct user turn).
	ActionReopen     Action = "reopen"      // Move a done or cancelled Task to Ready (Owner, or assignee on a live user turn).
	ActionResume     Action = "resume"      // Resume a Task needing attention during its bound Main attention wake turn.
	ActionClose      Action = "close"       // Close an in_progress or in_review Task on a direct user turn from a non-delivery Session.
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
// that applies the action. Bot write paths rely on the caller running
// session.CheckToolWrite in the same transaction first. Event routing uses the
// configured Source rule instead of the general creation path.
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
		if action == ActionResume {
			if !actor.isAssignee(task) || task.Status != StatusInProgress || task.Stopped != 0 ||
				!needsAttention(task) ||
				source != db.SourceWake || !strings.HasPrefix(actor.sourceID, AttentionWakePrefix(task.ID, task.Generation)) {
				return false, nil
			}
			resumes, err := q.CountRecentAttentionResumes(ctx, sqlc.CountRecentAttentionResumesParams{
				TaskID: task.ID, LastMilestoneAt: task.LastMilestoneAt,
			})
			if err != nil || resumes >= 1 {
				return false, err
			}
			return actor.sourceID != "", nil
		}
		if !user || !actor.isAssignee(task) || task.Stopped != 0 {
			return false, nil
		}
		if action == ActionReopen {
			// transition() allows a reopen only from done or cancelled.
			return actor.sourceID != "", nil
		}
		if !IsOpenStatus(task.Status) {
			return false, nil
		}
		if action == ActionClose {
			if task.Status != StatusInProgress && task.Status != StatusInReview {
				return false, nil
			}
			return actor.sourceID != "", nil
		}
		if action == ActionCancel {
			return actor.sourceID != "", nil
		}
		unreserved := !task.ResponsibleSessionID.Valid && (task.Status == StatusBacklog || task.Status == StatusReady)
		if action == ActionEdit || unreserved && (action == ActionStart || action == ActionLinkObject && task.Generation == 1) {
			return actor.sourceID != "", nil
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
	case ActionOwner, ActionCreate, ActionReopen, ActionResume, ActionClose:
		return false, nil
	}
	return false, nil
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
