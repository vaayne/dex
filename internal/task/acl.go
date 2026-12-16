package task

import (
	"context"
	"database/sql"
	"errors"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
)

// Role is the actor's permission level on a Task.
type Role int

const (
	RoleNone Role = iota
	RoleDelivery
	RoleManager
)

// Actor is the authenticated identity, separate from the source of the run input.
type Actor struct {
	kind      string
	botID     string
	child     bool
	main      bool
	sessionID int64
	sourceID  string
	runInputs []string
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
// Main and ordinary top-level conversations manage the Bot's Tasks. A Session
// in an active Task delivery (in_progress or in_review) stays scoped to that delivery.
func BotForInput(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, src sqlc.Submission, runInputs ...string) (Actor, error) {
	inputs := runInputs
	if len(inputs) == 0 && src.ID != "" {
		inputs = []string{src.ID}
	}
	_, scoped, err := ActiveDeliveryTask(ctx, q, conv.ID)
	return Actor{
		kind:      ActorBot,
		botID:     conv.BotID,
		sessionID: conv.ID,
		sourceID:  src.ID,
		runInputs: inputs,
		child:     conv.ParentID.Valid,
		main:      conv.ChannelKey == "main",
		scoped:    scoped,
	}, err
}

// Scoped reports whether the Actor is running inside a Task delivery Session.
func (a Actor) Scoped() bool { return a.scoped }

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

// CanCreate reports whether actor on source can create a new Task.
// Task creation requires an Owner HTTP request or a top-level non-child,
// non-delivery Bot Session on a direct user turn.
func CanCreate(actor Actor, source string) bool {
	if source != db.SourceUser {
		return false
	}
	if actor.kind == ActorOwner {
		return true
	}
	return actor.isBot() && !actor.child && !actor.scoped && actor.sourceID != ""
}

func isManager(actor Actor, source string, task sqlc.Task) bool {
	if actor.kind == ActorOwner {
		return source == db.SourceUser
	}
	if !actor.isBot() || actor.child || actor.scoped || actor.sourceID == "" {
		return false
	}
	if task.ID != "" && !actor.isAssignee(task) {
		return false
	}
	switch source {
	case db.SourceUser:
		return true
	case db.SourceWake, db.SourceChild:
		return actor.main
	default:
		return false
	}
}

// CanAct returns the actor's role on task:
//   - RoleManager: Owner HTTP, or Assignee Bot top-level non-child non-delivery
//     Session with trusted input (Main on user/wake/child, or non-Main on user).
//   - RoleDelivery: responsible Session bound to the current generation of an
//     in_progress Task.
//   - RoleNone: forbidden.
func CanAct(ctx context.Context, q *sqlc.Queries, actor Actor, source string, task sqlc.Task) (Role, error) {
	if isManager(actor, source, task) {
		return RoleManager, nil
	}
	bound, err := actor.bound(ctx, q, task.ID)
	if err != nil || !bound {
		return RoleNone, err
	}
	return RoleDelivery, nil
}
