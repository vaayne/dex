package session

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func eventMonitorInfo(row sqlc.TaskWait, resolvedAt, now int64) MonitorInfo {
	info := MonitorInfo{Type: "event", ID: "event-" + strconv.FormatInt(row.ID, 10), State: "scheduled",
		Prompt: row.EventType + " · " + row.ObjectType + " " + row.ObjectKey + " @ " + row.Revision,
		DueAt:  row.DeadlineAt.Int64, ExpiresAt: row.DeadlineAt.Int64}
	switch {
	case row.ResolvedBy.Valid:
		info.State, info.Outcome = "fired", "Observed from the trusted Source"
		if resolvedAt > 0 {
			info.EndedAt = &resolvedAt
		}
	case row.ClosedAt.Valid:
		info.State, info.EndedAt, info.Outcome = "cancelled", &row.ClosedAt.Int64, "Stopped without satisfying the condition"
	case now >= row.DeadlineAt.Int64:
		info.State, info.EndedAt = "expired", &row.DeadlineAt.Int64
	}
	return info
}

func registerTaskMonitor(ctx context.Context, q *sqlc.Queries, ledger *tasksvc.Ledger, conv sqlc.Session, source sqlc.Submission, wait tasksvc.Wait, now int64) (MonitorInfo, error) {
	row, err := ledger.RegisterWait(ctx, conv, source, wait, now)
	if err != nil {
		return MonitorInfo{}, err
	}
	var resolvedAt int64
	if row.ResolvedBy.Valid {
		event, err := q.GetEvent(ctx, row.ResolvedBy.String)
		if err != nil {
			return MonitorInfo{}, err
		}
		resolvedAt = event.ReceivedAt
	}
	return eventMonitorInfo(row, resolvedAt, now), nil
}

func (s *Service) stopEventMonitor(ctx context.Context, botID string, sessionID int64, key string, caller *engine.TaskContext) (MonitorInfo, error) {
	id, err := strconv.ParseInt(key, 10, 64)
	if err != nil {
		return MonitorInfo{}, ErrNotFound
	}
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return MonitorInfo{}, err
	}
	defer func() { _ = tx.Rollback() }()
	conv, err := q.GetSession(ctx, sessionID)
	if err != nil {
		return MonitorInfo{}, err
	}
	if conv.BotID != botID {
		return MonitorInfo{}, ErrNotFound
	}
	if t, ok, err := tasksvc.DeliveryTask(ctx, q, conv.ID); err != nil {
		return MonitorInfo{}, err
	} else if !ok || t.ResponsibleSessionID.Int64 != conv.ID {
		return MonitorInfo{}, ErrNotFound
	}
	if caller != nil {
		if _, _, err := liveToolSource(ctx, q, *caller); err != nil {
			return MonitorInfo{}, err
		}
	}
	now := s.now().UnixMilli()
	row, err := q.StopEventMonitor(ctx, sqlc.StopEventMonitorParams{ID: id, SessionID: sql.NullInt64{Int64: sessionID, Valid: true}, At: now})
	if errors.Is(err, sql.ErrNoRows) {
		return MonitorInfo{}, ErrNotFound
	}
	if err != nil {
		return MonitorInfo{}, err
	}
	if err := tx.Commit(); err != nil {
		return MonitorInfo{}, err
	}
	s.activityChanged()
	return eventMonitorInfo(row, 0, now), nil
}
