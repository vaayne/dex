package task

import (
	"context"
	"database/sql"
	"errors"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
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
	projectID sql.NullString
	kind      string
	botID     string
	child     bool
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
// Main manages Tasks it owns. A Session in an active Task delivery
// (in_progress or in_review) stays scoped to that delivery.
func BotForInput(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, src sqlc.Submission, runInputs ...string) (Actor, error) {
	inputs := runInputs
	if len(inputs) == 0 && src.ID != "" {
		inputs = []string{src.ID}
	}
	_, scoped, err := ActiveDeliveryTask(ctx, q, conv.ID)
	return Actor{
		kind:      ActorBot,
		projectID: conv.ProjectID, botID: conv.BotID,
		sessionID: conv.ID,
		sourceID:  src.ID,
		runInputs: inputs,
		child:     conv.ParentID.Valid,
		scoped:    scoped,
	}, err
}

// Scoped reports whether the Actor is running inside a Task delivery Session.
func (a Actor) Scoped() bool { return a.scoped }

func (a Actor) isBot() bool { return a.kind == ActorBot && a.botID != "" }

func (a Actor) isAssignee(task sqlc.Task) bool {
	return a.isBot() && a.botID == task.AssigneeBotID
}

func (a Actor) bound(ctx context.Context, q *sqlc.Queries, task sqlc.Task) (bool, error) {
	if !a.isBot() || !a.scoped || a.child || a.sourceID == "" {
		return false, nil
	}
	t, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: a.sourceID, SessionID: a.sessionID})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return t.ID == task.ID && t.Generation == task.Generation, err
}

// canWriteTask accepts an authenticated Session input or the Owner's HTTP request.
func (a Actor) canWriteTask(source string) bool {
	return a.kind == ActorOwner && source == db.SourceUser || a.isBot() && a.sourceID != ""
}

// canSubmitReview requires the current input of the responsible delivery Session.
func (a Actor) canSubmitReview(ctx context.Context, q *sqlc.Queries, t sqlc.Task) (bool, error) {
	if !a.isAssignee(t) || !t.ResponsibleSessionID.Valid || a.sessionID != t.ResponsibleSessionID.Int64 {
		return false, nil
	}
	return a.bound(ctx, q, t)
}

func isManager(ctx context.Context, q *sqlc.Queries, actor Actor, source string, task sqlc.Task) (bool, error) {
	if actor.kind == ActorOwner {
		return source == db.SourceUser, nil
	}
	switch source {
	case db.SourceUser, db.SourceWake, db.SourceChild:
		return actor.manages(ctx, q, task)
	default:
		return false, nil
	}
}

// CanAct identifies the roles used to steer delivery, answer Task questions,
// link plugin objects, and manage delivery Session settings.
//   - RoleManager: Owner HTTP, the Task Owner Main.
//   - RoleDelivery: responsible Session bound to the current generation of an
//     in_progress Task.
//   - RoleNone: forbidden.
func CanAct(ctx context.Context, q *sqlc.Queries, actor Actor, source string, task sqlc.Task) (Role, error) {
	if ok, err := isManager(ctx, q, actor, source, task); err != nil {
		return RoleNone, err
	} else if ok {
		return RoleManager, nil
	}
	bound, err := actor.bound(ctx, q, task)
	if err != nil || !bound {
		return RoleNone, err
	}
	return RoleDelivery, nil
}

// OwnerBotID identifies the Bot running the Task Owner Main. Old Tasks
// retain their last effective owner until UpdateTaskRoles pins it.
func OwnerBotID(t sqlc.Task) string {
	if t.ProjectID.Valid {
		return "coordinator"
	}
	if t.OwnerBotID.Valid {
		return t.OwnerBotID.String
	}
	return t.AssigneeBotID
}

func ownerMain(ctx context.Context, q *sqlc.Queries, t sqlc.Task) (int64, error) {
	return q.TaskOwnerMain(ctx, sqlc.TaskOwnerMainParams{BotID: OwnerBotID(t), ProjectID: t.ProjectID})
}

func (a Actor) manages(ctx context.Context, q *sqlc.Queries, t sqlc.Task) (bool, error) {
	if !a.isBot() || a.child || a.scoped || a.sourceID == "" || a.projectID != t.ProjectID || a.botID != OwnerBotID(t) {
		return false, nil
	}
	id, err := ownerMain(ctx, q, t)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return id == a.sessionID, err
}

// CheckProject enforces the same Project boundary as ListToolTasks.
// Management and delivery permissions are checked separately.
func (a Actor) CheckProject(t sqlc.Task) error {
	if a.projectID != t.ProjectID {
		return ErrForbidden
	}
	return nil
}
