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

// CanManage reports Rule A: Owner HTTP, or a non-child Bot on a direct user
// turn operating on its own Bot's Task (or creating a new top-level Task when
// not inside a delivery Session). Pure in-memory check.
func CanManage(actor Actor, source string, task sqlc.Task) bool {
	if source != db.SourceUser {
		return false
	}
	if actor.kind == ActorOwner {
		return true
	}
	if !actor.isBot() || actor.child || actor.sourceID == "" {
		return false
	}
	if task.ID == "" {
		return !actor.scoped
	}
	return actor.isAssignee(task)
}

// CanDeliver reports Rule B: the active delivery Session bound to the current
// generation of an in_progress Task on a user, task wake, or child result turn.
func CanDeliver(ctx context.Context, q *sqlc.Queries, actor Actor, source string, task sqlc.Task) (bool, error) {
	if task.Status != StatusInProgress {
		return false, nil
	}
	if source != db.SourceUser && source != db.SourceTask && source != db.SourceChild {
		return false, nil
	}
	return actor.bound(ctx, q, task.ID)
}

// CanWrite reports A ∪ B for general Task writes (PostEntry, Rename, SplitTask,
// linkObject, AuthorizeSessionLink). A scoped delivery Session stays isolated
// to its bound Task.
func CanWrite(ctx context.Context, q *sqlc.Queries, actor Actor, source string, task sqlc.Task) (bool, error) {
	if actor.scoped {
		return CanDeliver(ctx, q, actor, source, task)
	}
	if CanManage(actor, source, task) {
		return true, nil
	}
	return CanDeliver(ctx, q, actor, source, task)
}

// CanResumeAttention reports Rule C: the sole non-user write exception, allowing
// Main to resume a stalled or failed Task once per milestone during its matching
// task-attention wake turn.
func CanResumeAttention(ctx context.Context, q *sqlc.Queries, actor Actor, source string, task sqlc.Task) (bool, error) {
	if !actor.isBot() || actor.child || actor.scoped || actor.sourceID == "" {
		return false, nil
	}
	if !actor.isAssignee(task) || task.Status != StatusInProgress ||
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
	return true, nil
}

// AuthorizeSessionLink checks both the Task and the parent of the Session to link.
// The child can belong to another Bot; its parent still controls the link.
func AuthorizeSessionLink(ctx context.Context, q *sqlc.Queries, actor Actor, source string, task sqlc.Task, sessionID int64) error {
	allowed, err := CanWrite(ctx, q, actor, source, task)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrForbidden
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
