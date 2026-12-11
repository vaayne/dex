package session

import (
	"context"
	"database/sql"
	"errors"
	"strings"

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
	case c.ParentID != 0 || !strings.HasPrefix(c.ChannelKey, sessionPrefix) || c.EndedAt <= c.SeenAt:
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

// RecordOpened records an explicit history open. Excluded Sessions remain navigable.
func (s *Service) RecordOpened(ctx context.Context, botID string, id int64) error {
	changed, err := s.recordOwnerWork(ctx, botID, id)
	if err != nil || changed {
		return err
	}
	c, err := s.q.GetSession(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && c.BotID != botID {
		return ErrNotFound
	}
	return err
}

func (s *Service) recordOwnerWork(ctx context.Context, botID string, id int64) (bool, error) {
	n, err := s.q.RecordSessionWork(ctx, sqlc.RecordSessionWorkParams{WorkedAt: s.now().UnixMilli(), ID: id, BotID: botID})
	if err != nil {
		return false, err
	}
	if n > 0 {
		s.Changes.Publish(change.TopicBoard)
	}
	return n > 0, nil
}

// EffectiveRunnerID is the Runner that runs the input of c: its own, else its bot's.
func (c Session) EffectiveRunnerID() string {
	return c.effectiveRunnerID
}

// lastEnd names how the input that ended last ended. A rejected input never ran, so it is no result.
func lastEnd(status, reason sql.NullString, at sql.NullInt64) (string, int64) {
	if !status.Valid || reason.String == rejectedBusy {
		return "", 0
	}
	return turnOutcome(status.String, reason.String), at.Int64
}
