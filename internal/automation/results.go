package automation

import (
	"context"
	"database/sql"
	"errors"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// Result is a settled result that needs the owner's attention.
type Result struct {
	RunID          string `json:"runId"`
	BotID          string `json:"botId"`
	BotName        string `json:"botName"`
	AutomationID   string `json:"automationId"`
	AutomationName string `json:"automationName"`
	SessionID      int64  `json:"sessionId"`
	Outcome        string `json:"outcome"`
	Summary        string `json:"summary"`
	CreatedAt      int64  `json:"createdAt"`
	Read           bool   `json:"read"`
	Dismissed      bool   `json:"dismissed"`
	// RunnerID and Cwd are where the run started.
	RunnerID string `json:"runnerId"`
	Cwd      string `json:"cwd"`
}

// Results reads all bots in one query. Dismissed results are optional for direct links.
func (s *Service) Results(ctx context.Context, includeDismissed bool) ([]Result, error) {
	return s.ResultsForUser(ctx, s.owner(), includeDismissed)
}

func (s *Service) ResultsForUser(ctx context.Context, user string, includeDismissed bool) ([]Result, error) {
	rows, err := s.q.ListAutomationResults(ctx, sqlc.ListAutomationResultsParams{UserID: user, IncludeDismissed: includeDismissed})
	if err != nil {
		return nil, err
	}
	items := make([]Result, len(rows))
	for i, r := range rows {
		items[i] = Result{RunID: r.RunID, BotID: r.BotID, BotName: r.BotName, AutomationID: r.AutomationID, AutomationName: r.AutomationName, SessionID: r.SessionID, Outcome: r.Outcome, Summary: r.Summary, CreatedAt: r.CreatedAt, Read: r.ReadAt.Valid, Dismissed: r.DismissedAt.Valid, RunnerID: r.RunnerID, Cwd: r.Cwd}
	}
	return items, nil
}

// ReadResult keeps the first read time on repeated requests.
func (s *Service) ReadResult(ctx context.Context, id string) error {
	return s.markResult(ctx, id, false)
}

// DismissResult keeps the first dismissal time on repeated requests.
func (s *Service) DismissResult(ctx context.Context, id string) error {
	return s.markResult(ctx, id, true)
}

func (s *Service) markResult(ctx context.Context, id string, dismiss bool) error {
	return s.write(ctx, func(sc *Service) error {
		if sc.account != nil {
			row, err := sc.q.GetUserAutomationForRun(ctx, sqlc.GetUserAutomationForRunParams{RunID: id, UserID: sc.owner()})
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			sub, err := sc.q.GetSubmission(ctx, id)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			conv := sqlc.Session{ID: sub.SessionID, UserID: row.UserID, BotID: row.BotID}
			if _, err := sc.account.Check(ctx, sc.q, conv, id); err != nil {
				return err
			}
		}
		now := sql.NullInt64{Int64: sc.now().UnixMilli(), Valid: true}
		var n int64
		var err error
		if dismiss {
			n, err = sc.q.DismissAutomationResult(ctx, sqlc.DismissAutomationResultParams{ID: id, Now: now, UserID: sc.owner()})
		} else {
			n, err = sc.q.ReadAutomationResult(ctx, sqlc.ReadAutomationResultParams{ID: id, Now: now, UserID: sc.owner()})
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		sc.changed()
		return nil
	})
}
