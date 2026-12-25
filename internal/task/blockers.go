package task

import (
	"context"
	"encoding/json/v2"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// NoEventDeadline keeps an indefinite wait eligible for the existing bounded Event matcher.
var NoEventDeadline = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC).UnixMilli()

// Blocker describes an unresolved wait or an open Task question.
type Blocker struct {
	ExpiresAt       int64  `json:"expiresAt,omitzero"`
	Reason          string `json:"reason,omitempty"`
	SessionID       int64  `json:"sessionId,omitzero"`
	Check           bool   `json:"check,omitzero"`
	IntervalSeconds int    `json:"intervalSeconds,omitzero"`
	NextCheckAt     int64  `json:"nextCheckAt,omitzero"`
	CheckError      string `json:"checkError,omitempty"`
	Kind            string `json:"kind"`
	MonitorID       string `json:"monitorId,omitempty"`
	Namespace       string `json:"namespace,omitempty"`
	ObjectType      string `json:"objectType,omitempty"`
	ObjectKey       string `json:"objectKey,omitempty"`
	EventType       string `json:"eventType,omitempty"`
	QuestionID      string `json:"questionId,omitempty"`
	Question        string `json:"question,omitempty"`
}

// ComputeBlockers derives the current blockers without changing the Task.
// Pass snapshot queries when reading the Task and blockers together.
func ComputeBlockers(ctx context.Context, q *sqlc.Queries, task sqlc.Task) ([]Blocker, error) {
	if !IsOpenStatus(task.Status) {
		return nil, nil
	}
	monitors, err := q.ListTaskWaitMonitors(ctx, task.ID)
	if err != nil {
		return nil, err
	}
	questions, err := q.ListTaskQuestions(ctx, task.ID)
	if err != nil {
		return nil, err
	}
	blockers := make([]Blocker, 0, len(monitors)+len(questions))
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
		expires := m.ExpiresAt
		if expires == NoEventDeadline {
			expires = 0
		}
		var next int64
		var failure string
		if m.Command != "" {
			next = m.DueAt
			if strings.HasPrefix(m.Outcome, "check failed:") {
				failure = m.Outcome
			}
		}
		blockers = append(blockers, Blocker{
			ExpiresAt: expires, Reason: m.Prompt, SessionID: m.SessionID,
			Check: m.Command != "", IntervalSeconds: int(m.IntervalSeconds),
			NextCheckAt: next, CheckError: failure,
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
