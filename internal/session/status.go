package session

import (
	"context"
	"database/sql"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db/sqlc"
)

// Status states that the sidebar and the Board show. A Session in no state is idle.
const (
	StatusAttention = "attention"
	StatusRunning   = "running"
	StatusQueued    = "queued"
	StatusDone      = "done"
	StatusFailed    = "failed"
)

// Status is the current state of a Session for the Owner.
type Status struct {
	State string // empty when the session is idle
	// Since is when the running input started, or when the unread result ended.
	Since int64
}

// Status reports the state of c. Only a top-level Web Session keeps an unread result: the result
// of a child goes to its parent, and Main has its own row.
func (s *Service) Status(botID string, c Session) Status {
	switch {
	case s.WaitsForOwner(botID, c):
		return Status{State: StatusAttention}
	case c.RunningSince > 0:
		return Status{State: StatusRunning, Since: c.RunningSince}
	case c.Busy:
		return Status{State: StatusQueued}
	case c.ParentID != 0 || c.ChannelKey == MainKey || (c.AutomationID != "" && !c.HasOwnerMessage) || c.EndedAt <= c.SeenAt:
		return Status{}
	}
	switch c.Ended {
	case "done":
		return Status{State: StatusDone, Since: c.EndedAt}
	case "failed", "interrupted":
		return Status{State: StatusFailed, Since: c.EndedAt}
	}
	// The Owner stopped or withdrew the input, so there is nothing new to see.
	return Status{}
}

// WaitsForOwner reports whether c has an open Question or an ACP interaction that waits for the Owner.
func (s *Service) WaitsForOwner(botID string, c Session) bool {
	return c.Question != nil && c.Question.Status == "open" || s.AcpInteraction(botID, c) != nil
}

// MarkSeen records that the Owner saw session id of botID. It publishes a change only when an
// unread result became read, so repeated calls cost one write and no refresh.
func (s *Service) MarkSeen(ctx context.Context, botID string, id int64) error {
	n, err := s.q.MarkSessionSeen(ctx, sqlc.MarkSessionSeenParams{SeenAt: s.now().UnixMilli(), ID: id, BotID: botID})
	if err != nil {
		return err
	}
	if n > 0 {
		s.Changes.Publish(change.TopicSessions, change.TopicBoard)
	}
	return nil
}

// ListDescendantSessions returns the root session and all non-automation, non-task-delivery
// descendant sessions along parent_id, mapped by session ID to title.
func (s *Service) ListDescendantSessions(ctx context.Context, botID string, sessionID int64) (map[int64]string, error) {
	rows, err := s.q.ListDescendantSessions(ctx, sqlc.ListDescendantSessionsParams{
		SessionID: sessionID,
		BotID:     botID,
	})
	if err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(rows))
	for _, row := range rows {
		out[row.ID] = row.Title
	}
	return out, nil
}

// ListActiveMonitorCounts returns the number of active monitors per session ID.
func (s *Service) ListActiveMonitorCounts(ctx context.Context) (map[int64]int, error) {
	rows, err := s.q.ListActiveMonitorSessions(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int, len(rows))
	for _, row := range rows {
		out[row.SessionID] = int(row.ActiveCount)
	}
	return out, nil
}

// EffectiveRunnerID is the Runner that runs the input of c: its own, else its bot's.
func (c Session) EffectiveRunnerID() string {
	return c.effectiveRunnerID
}

// lastEnd names how the input that ended last ended. A rejected input never ran, so it is no result.
func lastEnd(status, reason sql.NullString, at sql.NullInt64) (string, int64) {
	if !status.Valid || reason.String == rejectedBusy || reason.String == "nothing_to_answer" {
		return "", 0
	}
	return turnOutcome(status.String, reason.String), at.Int64
}
