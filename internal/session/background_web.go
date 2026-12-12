package session

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/recally-io/dex/internal/background"
)

// ProcessOverview contains only the metadata visible in the Web Background list.
type ProcessOverview struct {
	ID         string
	State      string
	StartedAt  int64
	EndedAt    *int64
	ExitStatus *int
}

var ErrProcessStateUnknown = errors.New("cannot stop a Process whose state is unknown")

// ListProcessOverviews returns all active Processes and bounded recent records of an owned session.
func (s *Service) ListProcessOverviews(ctx context.Context, botID string, sessionID int64) ([]ProcessOverview, error) {
	if _, err := s.Get(ctx, botID, sessionID); err != nil {
		return nil, err
	}
	rows, err := s.q.ListBackgroundOverviews(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	out := make([]ProcessOverview, 0, len(rows))
	for _, row := range rows {
		out = append(out, processOverview(row.ID, row.State, row.ProcessStartedAt, row.EndedAt, row.ExitStatus))
	}
	return out, nil
}

// ProcessCommand returns literal, unexpanded command text. The caller must authorize the session.
func (s *Service) ProcessCommand(ctx context.Context, sessionID int64, id string) (string, error) {
	rawID, ok := strings.CutPrefix(id, "command-")
	if !ok || s.background == nil {
		return "", ErrNotFound
	}
	text, err := s.background.CommandText(ctx, sessionID, rawID)
	if errors.Is(err, background.ErrNotFound) {
		return "", ErrNotFound
	}
	return text, err
}

// StopProcess ends an owned Process. The caller must authorize the session.
func (s *Service) StopProcess(ctx context.Context, sessionID int64, id string) (ProcessOverview, error) {
	rawID, ok := strings.CutPrefix(id, "command-")
	if !ok || s.background == nil {
		return ProcessOverview{}, ErrNotFound
	}
	row, err := s.background.Stop(ctx, sessionID, rawID)
	switch {
	case errors.Is(err, background.ErrNotFound):
		return ProcessOverview{}, ErrNotFound
	case errors.Is(err, background.ErrInvalid) && row.State == background.StateUnknown:
		return ProcessOverview{}, ErrProcessStateUnknown
	case err != nil:
		return ProcessOverview{}, err
	}
	return processOverview(row.ID, row.State, row.ProcessStartedAt, row.EndedAt, row.ExitStatus), nil
}

func processOverview(id, state string, startedAt int64, endedAt, exitStatus sql.NullInt64) ProcessOverview {
	out := ProcessOverview{ID: "command-" + id, State: state, StartedAt: startedAt}
	if endedAt.Valid {
		out.EndedAt = new(endedAt.Int64)
	}
	if exitStatus.Valid {
		out.ExitStatus = new(int(exitStatus.Int64))
	}
	return out
}
