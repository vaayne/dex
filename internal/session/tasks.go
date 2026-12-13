package session

import (
	"context"
	"database/sql"
	"errors"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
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

// A nonzero generation reserves the Session even after its Task is deleted.
func hasDeliveryScope(c sqlc.Session) bool { return c.ScopeGeneration != 0 }

// Independent inputs have no Task receipt. Never let them bypass delivery
// ownership, including through a fork, steering or an Automation target.
func acceptsIndependentInput(c sqlc.Session) bool {
	return !hasDeliveryScope(c) && acceptsInput(c.ChannelKey, c.IsChild)
}

func isDeliverySession(c sqlc.Session) bool { return hasDeliveryScope(c) && c.IsChild == 0 }

// bindTaskChild uses the dispatch receipt, never a late link, as the source of scope.
func bindTaskChild(ctx context.Context, q *sqlc.Queries, l *tasksvc.Ledger, parent, child sqlc.Session, sourceID, turn string, now int64) error {
	parent, err := q.GetSession(ctx, parent.ID)
	if err != nil {
		return err
	}

	if !hasDeliveryScope(parent) {
		if hasDeliveryScope(child) {
			return ErrTaskConflict
		}
		return nil
	}
	if child.IsChild == 0 {
		return ErrTaskConflict
	}
	t, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: sourceID, SessionID: parent.ID})
	if err != nil {
		return err
	}
	if !hasDeliveryScope(child) {
		if err := tasksvc.ScopeSession(ctx, q, child.ID, t); err != nil {
			return err
		}
	} else if child.ScopeTaskID.String != t.ID || child.ScopeGeneration != t.Generation {
		return ErrTaskConflict
	}
	if err := tasksvc.BindInput(ctx, q, turn); err != nil {
		return err
	}
	return l.LinkSession(ctx, tasksvc.System, t, child.ID, false, now)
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
	if hasDeliveryScope(conv) {
		if !conv.ScopeTaskID.Valid || selected != "" && selected != conv.ScopeTaskID.String {
			return "", ErrTaskConflict
		}
		selected = conv.ScopeTaskID.String
	}
	if m.AnswersQuestion == "" {
		return selected, nil
	}
	linked, err := q.TaskForQuestion(ctx, sqlc.TaskForQuestionParams{QuestionID: m.AnswersQuestion, SessionID: conv.ID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if selected != "" && selected != linked {
		return "", ErrTaskConflict
	}
	return linked, nil
}

// promoteTaskQuestion opens the oldest settled Task question and queues its delivery in the same transaction.
func promoteTaskQuestion(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, now int64) error {
	question, err := q.PromoteQueuedQuestion(ctx, conv.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	source, err := q.GetSubmission(ctx, question.SourceSubmissionID)
	if err != nil {
		return err
	}
	_, err = writeOutboxOnSettle(ctx, q, source, conv, engine.Outcome{Status: "done", Answer: source.Answer.String}, now)
	return err
}

// ConfigureTasks binds Task entry notifications before the session service starts.
func (s *Service) ConfigureTasks(tasks *tasksvc.Service) {
	s.tasks = tasks
}

func recordTaskMessage(ctx context.Context, q *sqlc.Queries, l *tasksvc.Ledger, conv sqlc.Session, taskID string, m Message, now int64) error {
	switch {
	case hasDeliveryScope(conv):
		if err := tasksvc.BindInput(ctx, q, m.ID); err != nil {
			if errors.Is(err, tasksvc.ErrConflict) {
				return ErrTaskConflict
			}
			return err
		}
	case m.AnswersQuestion != "":
		// Legacy questions remain answerable in their original context. No Task authority follows.
		if err := q.AssociateTaskInput(ctx, sqlc.AssociateTaskInputParams{SubmissionID: m.ID, TaskID: taskID}); err != nil {
			return err
		}
	default:
		return ErrTaskConflict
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
