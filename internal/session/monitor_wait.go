package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

// Bind a manager's Monitor to the original delivery receipt, never to Main.
func waitTarget(ctx context.Context, q *sqlc.Queries, t sqlc.Task) (sqlc.Session, sqlc.Submission, error) {
	var source sqlc.Submission
	if t.Status != tasksvc.StatusInProgress || !t.ResponsibleSessionID.Valid {
		return sqlc.Session{}, source, tasksvc.ErrConflict
	}
	c, err := q.GetSession(ctx, t.ResponsibleSessionID.Int64)
	if err != nil {
		return c, source, err
	}
	if c.BotID != t.AssigneeBotID || c.AbortPending != 0 {
		return c, source, tasksvc.ErrConflict
	}
	source, err = q.WaitDeliveryInput(ctx, sqlc.WaitDeliveryInputParams{TaskID: t.ID, Generation: t.Generation, SessionID: c.ID})
	return c, source, err
}

func waitParams(a MonitorSetArgs, now time.Time) (sqlc.CreateMonitorParams, error) {
	p := sqlc.CreateMonitorParams{WaitFor: 1, TimeZone: "UTC", MaxRuns: 1, CheckEnv: "{}", Prompt: strings.TrimSpace(a.Prompt)}
	if p.Prompt == "" || len(p.Prompt) > 4096 || a.MaxRuns != 0 || a.ExpiresAt != "" || a.DelaySeconds != 0 || a.TimeZone != "" || a.At != "" || a.Env != nil || a.Vault {
		return p, tasksvc.ErrInvalid
	}
	if a.Command != "" {
		if a.Event != nil || len(a.Command) > 8192 || a.IntervalSeconds != 0 && (a.IntervalSeconds < 60 || a.IntervalSeconds > 604800) {
			return p, tasksvc.ErrInvalid
		}
		p.Command = a.Command
		if !a.Paused {
			p.IntervalSeconds = int64(a.IntervalSeconds)
			if p.IntervalSeconds == 0 {
				p.IntervalSeconds = 86400
			}
			p.DueAt = now.UnixMilli()
		}
		return p, nil
	}
	if a.IntervalSeconds != 0 || a.Paused {
		return p, tasksvc.ErrInvalid
	}
	if e := a.Event; e != nil {
		condition := tasksvc.Wait{Namespace: e.Namespace, Type: e.EventType, Revision: e.Revision, Object: tasksvc.Object{Type: e.ObjectType, Key: e.ObjectKey}}
		if e.DeadlineAt != 0 || !condition.ValidCondition() {
			return p, tasksvc.ErrInvalid
		}
		raw, err := json.Marshal(e)
		if err != nil {
			return p, err
		}
		// The existing Event matcher uses the deadline as the unmatched due time.
		p.ExpiresAt = tasksvc.NoEventDeadline
		p.DueAt = p.ExpiresAt
		p.EventFilter = string(raw)
	}
	return p, nil
}

// CreateUserMonitor binds a quiet wait to this user's original Task delivery.
func (s *Service) CreateUserMonitor(ctx context.Context, user, bot string, id int64, a MonitorSetArgs) (MonitorInfo, error) {
	if !a.Wait || a.Event != nil || a.Command != "" || a.TaskID == "" {
		return MonitorInfo{}, tasksvc.ErrInvalid
	}
	s.admissionMu.RLock()
	defer s.admissionMu.RUnlock()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.leaseUntil.Load() != 0 {
		return MonitorInfo{}, engine.ErrMaintenance
	}
	now := s.now()
	p, err := waitParams(a, now)
	if err != nil {
		return MonitorInfo{}, err
	}
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return MonitorInfo{}, err
	}
	defer func() { _ = tx.Rollback() }()
	t, err := tasksvc.Lookup(ctx, q, user, a.TaskID)
	if errors.Is(err, sql.ErrNoRows) {
		return MonitorInfo{}, ErrNotFound
	}
	if err != nil {
		return MonitorInfo{}, err
	}
	if t.AssigneeBotID != bot || t.ResponsibleSessionID.Int64 != id {
		return MonitorInfo{}, tasksvc.ErrConflict
	}
	c, source, err := waitTarget(ctx, q, t)
	if err != nil {
		return MonitorInfo{}, err
	}
	if c.UserID != user {
		return MonitorInfo{}, ErrNotFound
	}
	if s.accountTasks != nil {
		if _, err := s.accountTasks.Check(ctx, q, c, source.ID); err != nil {
			return MonitorInfo{}, err
		}
	}
	p.CreatedAt = now.UnixMilli()
	p.OperationKey = uuid.NewV7().String()
	ledger := s.tasks.Ledger(q)
	info, err := s.registerMonitor(ctx, q, ledger, c, source, p)
	if err != nil {
		return MonitorInfo{}, err
	}
	if err := tx.Commit(); err != nil {
		return MonitorInfo{}, err
	}
	s.tasks.Notify(ledger)
	s.signal(id)
	s.activityChanged()
	return info, nil
}

// UpdateUserWaitMonitor serializes a wait update with dispatch and checks the account grant.
func (s *Service) UpdateUserWaitMonitor(ctx context.Context, user, bot string, id int64, key, action string, seconds *int) (MonitorInfo, error) {
	mid, ok := strings.CutPrefix(key, "schedule-")
	if !ok {
		return MonitorInfo{}, ErrNotFound
	}
	unlock, err := s.lockSession(ctx, id)
	if err != nil {
		return MonitorInfo{}, err
	}
	defer unlock()
	s.admissionMu.RLock()
	defer s.admissionMu.RUnlock()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.leaseUntil.Load() != 0 {
		return MonitorInfo{}, engine.ErrMaintenance
	}
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return MonitorInfo{}, err
	}
	defer func() { _ = tx.Rollback() }()
	row, err := q.GetMonitor(ctx, mid)
	if errors.Is(err, sql.ErrNoRows) {
		return MonitorInfo{}, ErrNotFound
	}
	if err != nil {
		return MonitorInfo{}, err
	}
	if row.SessionID != id || row.BotID != bot || row.WaitFor == 0 {
		return MonitorInfo{}, ErrNotFound
	}
	if user != "" {
		if err := s.authorizeQuietMonitor(ctx, q, user, row); err != nil {
			return MonitorInfo{}, err
		}
		if action == "check" || action == "frequency" {
			if _, err := q.AccountAdminEpoch(ctx, user); err != nil {
				return MonitorInfo{}, s.accountTasks.Denied
			}
		}
	}
	if row.State != "scheduled" {
		return MonitorInfo{}, tasksvc.ErrConflict
	}
	t, err := q.TaskForScopedReceipt(ctx, row.SourceSubmissionID)
	if errors.Is(err, sql.ErrNoRows) {
		return MonitorInfo{}, tasksvc.ErrConflict
	}
	if err != nil {
		return MonitorInfo{}, err
	}
	if t.ResponsibleSessionID.Int64 != id || t.AssigneeBotID != bot || user != "" && t.UserID != user {
		return MonitorInfo{}, tasksvc.ErrConflict
	}
	now := s.now().UnixMilli()
	ledger := s.tasks.Ledger(q)
	if action != "frequency" && seconds != nil {
		return MonitorInfo{}, tasksvc.ErrInvalid
	}
	switch action {
	case "resume":
		n, err := q.CancelMonitor(ctx, sqlc.CancelMonitorParams{ID: mid, SessionID: id, UpdatedAt: now})
		if err != nil {
			return MonitorInfo{}, err
		}
		if n != 1 {
			return MonitorInfo{}, tasksvc.ErrConflict
		}
		if _, err := ledger.PostEntry(ctx, tasksvc.Owner, db.SourceUser, t, tasksvc.PostEntryParams{Content: "Resume delivery after releasing Monitor " + key + "."}, now); err != nil {
			return MonitorInfo{}, err
		}
	case "frequency", "check":
		interval, due := row.IntervalSeconds, now
		if action == "frequency" {
			if seconds == nil || *seconds != 0 && (*seconds < 60 || *seconds > 604800) {
				return MonitorInfo{}, tasksvc.ErrInvalid
			}
			interval = int64(*seconds)
			due = 0
			if interval > 0 {
				due = now + interval*1000
			}
		}
		n, err := q.ScheduleWaitCheck(ctx, sqlc.ScheduleWaitCheckParams{ID: mid, UpdatedAt: now, DueAt: due, IntervalSeconds: interval})
		if err != nil {
			return MonitorInfo{}, err
		}
		if n != 1 {
			return MonitorInfo{}, tasksvc.ErrConflict
		}
	default:
		return MonitorInfo{}, tasksvc.ErrInvalid
	}
	row, err = q.GetMonitor(ctx, mid)
	if err != nil {
		return MonitorInfo{}, err
	}
	if err := tx.Commit(); err != nil {
		return MonitorInfo{}, err
	}
	s.tasks.Notify(ledger)
	s.signal(id)
	s.activityChanged()
	return monitorInfo(row), nil
}

// authorizeQuietMonitor rejects host command monitors for non-admin members and checks grants under the writer lock.
func (s *Service) authorizeQuietMonitor(ctx context.Context, q *sqlc.Queries, user string, row sqlc.Monitor) error {
	conv, err := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{
		UserID: user, BotID: row.BotID, SessionID: row.SessionID,
	})
	if err != nil {
		return err
	}
	if s.accountTasks == nil {
		return ErrNotFound
	}
	_, adminErr := q.AccountAdminEpoch(ctx, user)
	isAdmin := adminErr == nil
	if !isAdmin && (row.WaitFor != 1 || row.Command != "" || row.Kind != "timer") {
		return s.accountTasks.Denied
	}
	_, err = s.accountTasks.Check(ctx, q, conv, row.SourceSubmissionID)
	if err != nil && isAdmin && s.accountTasks.CheckSession != nil {
		return s.accountTasks.CheckSession(ctx, q, conv)
	}
	return err
}
