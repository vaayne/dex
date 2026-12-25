package task

import (
	"context"
	"encoding/json/v2"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// Blocker describes an unresolved wait or an open Task question.
type Blocker struct {
	ExternalWait *ExternalWait `json:"externalWait,omitempty"`
	NextCheckAt  int64         `json:"nextCheckAt,omitzero"`
	CheckError   string        `json:"checkError,omitempty"`
	Kind         string        `json:"kind"`
	MonitorID    string        `json:"monitorId,omitempty"`
	Namespace    string        `json:"namespace,omitempty"`
	ObjectType   string        `json:"objectType,omitempty"`
	ObjectKey    string        `json:"objectKey,omitempty"`
	EventType    string        `json:"eventType,omitempty"`
	QuestionID   string        `json:"questionId,omitempty"`
	Question     string        `json:"question,omitempty"`
}

// ComputeBlockers derives the current blockers without changing the Task.
// Pass snapshot queries when reading the Task and blockers together.
func ComputeBlockers(ctx context.Context, q *sqlc.Queries, task sqlc.Task) ([]Blocker, error) {
	if !IsOpenStatus(task.Status) {
		return nil, nil
	}
	monitors, err := q.ListTaskEventMonitors(ctx, task.ID)
	if err != nil {
		return nil, err
	}
	questions, err := q.ListTaskQuestions(ctx, task.ID)
	if err != nil {
		return nil, err
	}
	blockers := make([]Blocker, 0, len(monitors)+len(questions))
	if task.ExternalWait != "" {
		var state waitState
		if err := json.Unmarshal([]byte(task.ExternalWait), &state); err != nil {
			return nil, err
		}
		blockers = append(blockers, Blocker{Kind: "external", ExternalWait: &state.ExternalWait, NextCheckAt: task.NextCheckAt.Int64, CheckError: state.CheckError})
	}
	for _, m := range monitors {
		var filter struct {
			Namespace  string `json:"namespace"`
			ObjectType string `json:"objectType"`
			ObjectKey  string `json:"objectKey"`
			EventType  string `json:"eventType"`
		}
		if m.EventFilter != "" {
			if err := json.Unmarshal([]byte(m.EventFilter), &filter); err != nil {
				return nil, err
			}
		}
		blockers = append(blockers, Blocker{
			Kind:       "wait",
			MonitorID:  "schedule-" + m.ID,
			Namespace:  filter.Namespace,
			ObjectType: filter.ObjectType,
			ObjectKey:  filter.ObjectKey,
			EventType:  filter.EventType,
		})
	}
	for _, q := range questions {
		blockers = append(blockers, Blocker{Kind: "question", QuestionID: q.ID, Question: q.Text})
	}
	return blockers, nil
}
