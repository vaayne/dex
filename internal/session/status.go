package session

import (
	"cmp"
	"context"
	"database/sql"
	"errors"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
	tasksvc "github.com/vaayne/dex/internal/task"
)

// Status states that the sidebar and the Board show. A Session in no state is idle.
const (
	StatusAttention = "attention"
	StatusRunning   = "running"
	StatusQueued    = "queued"
	StatusOffline   = "offline"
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
func (s *Service) Status(c Session) Status {
	switch {
	case c.WaitsForOwner():
		return Status{State: StatusAttention, Since: c.Question.CreatedAt}
	case c.Busy && s.waitingForRunner(c):
		return Status{State: StatusOffline}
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

// WaitsForOwner reports whether c has an open Question.
func (c Session) WaitsForOwner() bool {
	return c.Question != nil && c.Question.Status == "open"
}

// EffectiveProvider returns the resolved provider ID for the Session.
func (c Session) EffectiveProvider() string { return c.effectiveProvider }

// EffectiveModelID returns the resolved model ID for the Session.
func (c Session) EffectiveModelID() string { return c.effectiveModelID }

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

// MarkWorkSeen updates only the selected Bot and Session pairs from Work.
func (s *Service) MarkWorkSeen(ctx context.Context, user, selections string) error {
	n, err := s.q.MarkWorkSeen(ctx, sqlc.MarkWorkSeenParams{UserID: cmp.Or(user, "owner"), Selections: selections, Now: s.now().UnixMilli()})
	if err == nil && n > 0 {
		if user == "" {
			s.Changes.Publish(change.TopicSessions, change.TopicBoard)
		} else {
			s.Changes.PublishFor(user, change.TopicSessions, change.TopicBoard)
		}
	}
	return err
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
func (s *Service) ListActiveMonitorCounts(ctx context.Context, user string) (map[int64]int, error) {
	rows, err := s.q.ListActiveMonitorSessions(ctx, user)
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

// LiveState contains only the facts a stream needs to report activity.
type LiveState struct {
	ID, ParentID, ExecutionID int64
	Busy, WaitsForOwner       bool
}

func (s *Service) LiveState(ctx context.Context, botID string, id int64) (LiveState, error) {
	r, err := s.q.GetLiveState(ctx, sqlc.GetLiveStateParams{ID: id, BotID: botID})
	if errors.Is(err, sql.ErrNoRows) {
		return LiveState{}, ErrNotFound
	}
	if err != nil {
		return LiveState{}, err
	}
	return LiveState{ID: r.ID, ParentID: r.ParentID.Int64, ExecutionID: r.ExecutionID.Int64, Busy: r.Busy != 0, WaitsForOwner: r.QuestionStatus == "open"}, nil
}

// BoardSessions returns activity for the user across their Bot conversations.
func (s *Service) BoardSessions(ctx context.Context, user string) ([]Session, error) {
	rows, err := s.q.ListBoardSessions(ctx, user)
	if err != nil {
		return nil, err
	}
	questions, err := s.q.ListBoardQuestions(ctx, user)
	if err != nil {
		return nil, err
	}
	open := make(map[int64]sqlc.ListBoardQuestionsRow, len(questions))
	for _, q := range questions {
		open[q.Question.SessionID] = q
	}
	out := make([]Session, 0, len(rows))
	for _, r := range rows {
		if isolatedEventSession(r.ChannelKey) || r.ChannelKey != MainKey && r.AutomationID != "" && r.HasOwnerMessage == 0 {
			continue
		}
		c := Session{ID: r.ID, BotID: r.BotID, ChannelKey: r.ChannelKey, Title: r.Title, ParentID: r.ParentID.Int64,
			ExecutionID: r.ExecutionID.Int64, SeenAt: r.SeenAt, UpdatedAt: r.UpdatedAt, Busy: r.Busy != 0, RunningSince: r.RunningSince,
			effectiveRunnerID: cmp.Or(r.RunnerID, r.BotRunnerID, runner.LocalID), AutomationID: r.AutomationID, HasOwnerMessage: r.HasOwnerMessage != 0}
		c.Ended, c.EndedAt = lastEnd(r.LastStatus, r.LastReason, r.LastSettledAt)
		if row, ok := open[c.ID]; ok && row.Question.BotID == c.BotID {
			q, err := questionOf(row.Question)
			if err != nil {
				return nil, err
			}
			c.Question = &q
			if row.TaskNumber.Valid {
				c.TaskKey, c.TaskTitle = tasksvc.FormatKey(row.TaskNumber.Int64), row.TaskTitle.String
			}
		}
		out = append(out, c)
	}
	return out, nil
}
