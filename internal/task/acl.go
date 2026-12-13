package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/recally-io/dex/internal/db/sqlc"
)

// Actor is the authenticated identity, separate from the run origin.
type Actor struct {
	kind        string
	botID       string
	child       bool
	sessionID   int64
	executionID string
	sourceID    string
	scoped      bool
}

var (
	Owner  = Actor{kind: ActorOwner}
	Source = Actor{kind: ActorExternal}
	System = Actor{kind: ActorSystem}
)

// Bot identifies the assignee independently of its default conversation.
func Bot(botID string) Actor { return Actor{kind: ActorBot, botID: botID} }

// BotForInput preserves the exact source for transaction-local authorization.
// Main and ordinary conversations have the same Board policy.
func BotForInput(conv sqlc.Session, src sqlc.Submission) Actor {
	return Actor{kind: ActorBot, botID: conv.BotID, sessionID: conv.ID, sourceID: src.ID,
		child: conv.IsChild != 0, scoped: conv.ScopeGeneration != 0}
}

func ExternalAgent(executionID string) Actor {
	return Actor{kind: ActorExternalAgent, executionID: executionID}
}

type Origin string

const (
	OriginUser          Origin = "user"
	OriginTaskWake      Origin = "task_wake"
	OriginSessionResult Origin = "session_result"
	OriginWake          Origin = "wake"
	OriginOther         Origin = "other"
)

type Action string

const (
	ActionPost             Action = "post"
	ActionDispatchExternal Action = "dispatch_external"
	ActionLinkObject       Action = "link_object"
	ActionTransition       Action = "transition"
	ActionComplete         Action = "complete"
	ActionSubmitReview     Action = "submit_review"
	ActionReview           Action = "review"
	ActionSplit            Action = "split"

	ActionCreateTopLevel Action = "create_top_level"
	ActionOwnerLifecycle Action = "owner_lifecycle"
	ActionLinkSession    Action = "link_session"
	ActionRename         Action = "rename"
)

func (a Actor) isBot() bool { return a.kind == ActorBot && a.botID != "" }

func (a Actor) isAssignee(task sqlc.Task) bool {
	return a.isBot() && a.botID == task.AssigneeBotID
}

func (a Actor) bound(ctx context.Context, q *sqlc.Queries, taskID string) (bool, error) {
	switch {
	case a.isBot() && a.scoped && !a.child && a.sourceID != "":
		t, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: a.sourceID, SessionID: a.sessionID})
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return t.ID == taskID, err
	case a.kind == ActorExternalAgent && a.executionID != "":
		return q.HasTaskExternalExecution(ctx, sqlc.HasTaskExternalExecutionParams{TaskID: taskID, ID: a.executionID})
	default:
		return false, nil
	}
}

func CanRead(ctx context.Context, q *sqlc.Queries, actor Actor, task sqlc.Task) (bool, error) {
	if actor.kind == ActorOwner || !actor.scoped && !actor.child && actor.isAssignee(task) {
		return true, nil
	}
	return actor.bound(ctx, q, task.ID)
}

// CanWrite checks role and run origin. Call it inside the transaction that applies the action.
// Event routing uses the configured Source rule instead of the general creation path.
func CanWrite(ctx context.Context, q *sqlc.Queries, actor Actor, origin Origin, task sqlc.Task, action Action) (bool, error) {
	owner := actor.kind == ActorOwner
	user := origin == OriginUser
	if owner {
		return user && (action != ActionSplit || task.AuthorizedByRootID.Valid), nil
	}
	if action == ActionCreateTopLevel {
		return user && actor.isBot() && !actor.child && !actor.scoped, nil
	}
	if actor.kind == ActorExternalAgent && origin == OriginUser && action == ActionPost {
		return actor.bound(ctx, q, task.ID)
	}
	if !actor.isBot() || actor.child {
		return false, nil
	}
	if !actor.scoped {
		if !user || !actor.isAssignee(task) || task.Stopped != 0 || !IsOpenStatus(task.Status) {
			return false, nil
		}
		unreserved := !task.ResponsibleSessionID.Valid && (task.Status == StatusBacklog || task.Status == StatusReady)
		if action == ActionPost || action == ActionRename || action == ActionTransition && unreserved {
			return actor.directUser(ctx, q)
		}
		return false, nil
	}
	if origin != OriginUser && origin != OriginTaskWake && origin != OriginSessionResult {
		return false, nil
	}
	bound, err := actor.bound(ctx, q, task.ID)
	if err != nil || !bound {
		return false, err
	}
	switch action {
	case ActionPost, ActionRename, ActionLinkSession, ActionLinkObject, ActionTransition, ActionComplete, ActionSubmitReview:
		return true, nil
	case ActionSplit:
		return task.AuthorizedByRootID.Valid, nil
	case ActionDispatchExternal, ActionReview, ActionCreateTopLevel, ActionOwnerLifecycle:
		return false, nil
	}
	return false, nil
}

// CanLinkPluginObject preserves linking from a selected Source on a direct, live
// user turn without authorizing general writes to an unstarted Task.
func CanLinkPluginObject(ctx context.Context, q *sqlc.Queries, actor Actor, origin Origin, task sqlc.Task) (bool, error) {
	if allowed, err := CanWrite(ctx, q, actor, origin, task, ActionLinkObject); allowed || err != nil {
		return allowed, err
	}
	if origin != OriginUser || actor.child || actor.scoped || !actor.isAssignee(task) || task.Stopped != 0 ||
		task.Generation != 1 || task.ResponsibleSessionID.Valid || (task.Status != StatusReady && task.Status != StatusBacklog) {
		return false, nil
	}
	return actor.directUser(ctx, q)
}

func (actor Actor) directUser(ctx context.Context, q *sqlc.Queries) (bool, error) {
	if actor.sourceID == "" {
		return false, nil
	}
	source, err := q.GetSubmission(ctx, actor.sourceID)
	if err != nil {
		return false, err
	}
	return source.SessionID == actor.sessionID && source.Kind == "message" && source.Producer == "user" &&
		!source.ParentRequestID.Valid && source.Status == "pending" && source.StopRequested == 0 && source.ChannelRevoked == 0, nil
}

// AuthorizeSessionLink checks both the Task and the parent of the Session to link.
// The child can belong to another Bot; its parent still controls the link.
func AuthorizeSessionLink(ctx context.Context, q *sqlc.Queries, actor Actor, origin Origin, task sqlc.Task, sessionID int64) error {
	if err := authorize(ctx, q, actor, origin, task, ActionLinkSession); err != nil {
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

func authorize(ctx context.Context, q *sqlc.Queries, actor Actor, origin Origin, task sqlc.Task, action Action) error {
	ok, err := CanWrite(ctx, q, actor, origin, task, action)
	if err == nil && !ok {
		return ErrForbidden
	}
	return err
}
