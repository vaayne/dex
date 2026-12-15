package session

import (
	"context"
	"database/sql"
	"errors"

	"github.com/recally-io/dex/internal/db/sqlc"
	tasksvc "github.com/recally-io/dex/internal/task"
)

// ErrTaskConflict means the selected Task does not match the question.
var ErrTaskConflict = errors.New("the question belongs to different work; select the matching Task or send a note")

func taskForInput(ctx context.Context, q *sqlc.Queries, id string) (string, error) {
	taskID, err := q.TaskForInput(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return taskID, err
}

// inDelivery reports whether c is the responsible Session of an actively
// running Task or one of its descendants.
func inDelivery(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (bool, error) {
	_, ok, err := tasksvc.ActiveDeliveryTask(ctx, q, c.ID)
	return ok, err
}

// deliveryScope also counts a receipt bound to a Task. A fence ends the
// delivery of the Session, but a late result, wake or Monitor of the old
// generation must stay fenced.
func deliveryScope(ctx context.Context, q *sqlc.Queries, c sqlc.Session, receipt string) (bool, error) {
	if _, err := q.TaskForInput(ctx, receipt); err == nil {
		return true, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	return inDelivery(ctx, q, c)
}

// Independent inputs have no Task receipt. Never let them bypass delivery
// ownership, including through a fork, channel routing, or an Automation target.
func acceptsIndependentInput(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (bool, error) {
	if dreaming, err := InDream(ctx, q, c); err != nil || dreaming {
		return false, err
	}
	scoped, err := inDelivery(ctx, q, c)
	return !scoped, err
}

// bindTaskChild binds a child turn that a delivery Session dispatches. The
// child is in the delivery through its parent.
func bindTaskChild(ctx context.Context, q *sqlc.Queries, l *tasksvc.Ledger, parent, child sqlc.Session, sourceID, turn string, now int64) error {
	if scoped, err := inDelivery(ctx, q, parent); err != nil || !scoped {
		return err
	}
	t, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: sourceID, SessionID: parent.ID})
	if err != nil {
		return err
	}
	if err := tasksvc.BindInput(ctx, q, turn); err != nil {
		return err
	}
	return l.LinkSession(ctx, tasksvc.System, t, child.ID, now)
}

func taskForMessage(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, m Message) (string, error) {
	selected := m.TaskID
	if _, ok := tasksvc.ParseKey(selected); ok {
		task, err := tasksvc.Lookup(ctx, q, selected)
		if err != nil {
			return "", err
		}
		selected = task.ID
	}
	t, activeDelivery, err := tasksvc.ActiveDeliveryTask(ctx, q, conv.ID)
	if err != nil {
		return "", err
	}
	if activeDelivery {
		if selected != "" && selected != t.ID {
			return "", ErrTaskConflict
		}
		selected = t.ID
	} else if selected == "" {
		return "", nil
	}
	if m.AnswersQuestion == "" {
		return selected, nil
	}
	linked, err := q.TaskForQuestion(ctx, sqlc.TaskForQuestionParams{QuestionID: m.AnswersQuestion, SessionID: conv.ID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if selected != linked {
		return "", ErrTaskConflict
	}
	return linked, nil
}

// ConfigureTasks binds Task entry notifications before the session service starts.
func (s *Service) ConfigureTasks(tasks *tasksvc.Service) {
	s.tasks = tasks
}

func recordTaskMessage(ctx context.Context, q *sqlc.Queries, l *tasksvc.Ledger, taskID string, m Message, now int64) error {
	if err := tasksvc.BindInput(ctx, q, m.ID); err != nil {
		if errors.Is(err, tasksvc.ErrConflict) {
			return ErrTaskConflict
		}
		return err
	}
	// Implicit delivery chat already has a durable Session transcript. Only
	// explicitly addressed Board messages and decisions belong on the Timeline.
	if m.TaskID == "" && m.AnswersQuestion == "" {
		return nil
	}
	t, err := q.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	return l.RecordOwnerMessage(ctx, t, m.Content, now)
}
