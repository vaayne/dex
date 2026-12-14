package task

import (
	"context"

	"github.com/recally-io/dex/internal/db/sqlc"
)

// Blocker describes a sibling dependency, unresolved wait, or open Task question.
type Blocker struct {
	Kind       string `json:"kind"`
	TaskKey    string `json:"taskKey,omitempty"`
	WaitID     int64  `json:"waitId,omitzero"`
	Namespace  string `json:"namespace,omitempty"`
	ObjectType string `json:"objectType,omitempty"`
	ObjectKey  string `json:"objectKey,omitempty"`
	EventType  string `json:"eventType,omitempty"`
	QuestionID string `json:"questionId,omitempty"`
	Question   string `json:"question,omitempty"`
}

// ComputeBlockers derives the current blockers without changing the Task.
// Pass snapshot queries when reading the Task and blockers together.
func ComputeBlockers(ctx context.Context, q *sqlc.Queries, task sqlc.Task) ([]Blocker, error) {
	if !IsOpenStatus(task.Status) {
		return nil, nil
	}
	waits, err := q.ListUnresolvedTaskWaits(ctx, task.ID)
	if err != nil {
		return nil, err
	}
	questions, err := q.ListTaskQuestions(ctx, task.ID)
	if err != nil {
		return nil, err
	}
	dependencies, err := q.ListTaskDependencies(ctx, task.ID)
	if err != nil {
		return nil, err
	}
	blockers := make([]Blocker, 0, len(waits)+len(questions)+len(dependencies))
	for _, upstream := range dependencies {
		if upstream.Status != StatusDone {
			blockers = append(blockers, Blocker{Kind: "dependency", TaskKey: FormatKey(upstream.Number)})
		}
	}
	for _, w := range waits {
		blockers = append(blockers, Blocker{Kind: "wait", WaitID: w.ID, Namespace: w.Namespace, ObjectType: w.ObjectType, ObjectKey: w.ObjectKey, EventType: w.EventType})
	}
	for _, q := range questions {
		blockers = append(blockers, Blocker{Kind: "question", QuestionID: q.ID, Question: q.Text})
	}
	return blockers, nil
}
