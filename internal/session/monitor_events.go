package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strconv"
	"uuid"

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

func (s *Service) ToolMonitorEvent(ctx context.Context, caller engine.TaskContext, a EventMonitorArgs) (MonitorInfo, error) {
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return MonitorInfo{}, err
	}
	defer func() { _ = tx.Rollback() }()
	conv, source, err := liveToolSource(ctx, q, caller)
	if err != nil {
		return MonitorInfo{}, err
	}
	now := s.now().UnixMilli()
	wait := tasksvc.Wait{
		Namespace: a.Namespace, Type: a.EventType, Revision: a.Revision, Deadline: a.DeadlineAt, Object: tasksvc.Object{Type: a.ObjectType, Key: a.ObjectKey},
	}
	ledger := tasksvc.NewLedger(q)
	var info MonitorInfo
	if hasDeliveryScope(conv) {
		info, err = registerTaskMonitor(ctx, q, ledger, conv, source, wait, now)
	} else {
		if conv.IsChild != 0 || !Writable(conv.ChannelKey) || !activeMonitorTarget(conv) || source.ChannelRevoked != 0 {
			return MonitorInfo{}, errMonitorTarget
		}
		if !wait.ValidMonitor(now) {
			return MonitorInfo{}, tasksvc.ErrInvalid
		}
		info, err = s.registerSourceMonitor(ctx, q, conv, source, caller.Key, a, now)
	}
	if err != nil {
		return MonitorInfo{}, err
	}
	if err := tx.Commit(); err != nil {
		return MonitorInfo{}, err
	}
	s.tasks.Notify(ledger)
	s.activityChanged()
	return info, nil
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
	if conv.BotID != botID || !isDeliverySession(conv) {
		return MonitorInfo{}, ErrNotFound
	}
	if caller != nil {
		if _, err := liveSource(ctx, q, *caller); err != nil {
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

// Outside delivery a match wakes the original Session, never a Task. Pin the
// same execution and runner as reminders. Until a match, only expiry is due.
func (s *Service) registerSourceMonitor(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, source sqlc.Submission, key string, a EventMonitorArgs, now int64) (MonitorInfo, error) {
	if prior, err := q.GetMonitorByOperationKey(ctx, key); err == nil {
		if prior.SessionID != conv.ID || prior.SourceSubmissionID != source.ID || prior.EventFilter == "" {
			return MonitorInfo{}, errMonitorTarget
		}
		return monitorInfo(prior), nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return MonitorInfo{}, err
	}
	if err := checkMonitorCapacity(ctx, q, conv.ID); err != nil {
		return MonitorInfo{}, err
	}
	root, depth, err := s.monitorChain(ctx, q, source)
	if err != nil {
		return MonitorInfo{}, err
	}
	runnerID, rev, err := monitorRunner(ctx, q, conv)
	if err != nil {
		return MonitorInfo{}, err
	}
	filter, err := json.Marshal(a)
	if err != nil {
		return MonitorInfo{}, err
	}
	id := uuid.NewV7().String()
	_, err = q.CreateMonitor(ctx, sqlc.CreateMonitorParams{
		ID: id, OperationKey: key, BotID: conv.BotID, SessionID: conv.ID, SourceSubmissionID: source.ID,
		RootRequestID: root, ChainDepth: depth, DueAt: a.DeadlineAt, ExpiresAt: a.DeadlineAt, MaxRuns: 1,
		TimeZone: "UTC", CheckEnv: "{}", EventFilter: string(filter), CreatedAt: now, UpdatedAt: now,
		Prompt:            a.EventType + " · " + a.ObjectType + " " + a.ObjectKey + " @ " + a.Revision,
		TargetExecutionID: conv.ExecutionID.Int64, TargetRunnerID: runnerID, TargetRunnerRevision: rev, TargetCwd: conv.Cwd,
	})
	if err != nil {
		return MonitorInfo{}, err
	}
	if err := q.MatchSourceMonitors(ctx, sqlc.MatchSourceMonitorsParams{BotID: conv.BotID, Now: now}); err != nil {
		return MonitorInfo{}, err
	}
	row, err := q.GetMonitor(ctx, id)
	if err != nil {
		return MonitorInfo{}, err
	}
	return monitorInfo(row), nil
}
