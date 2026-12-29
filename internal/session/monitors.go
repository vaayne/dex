package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/background"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	tasksvc "github.com/vaayne/dex/internal/task"
)

const (
	minMonitorDelay        = 60 * time.Second
	maxMonitorHorizon      = 7 * 24 * time.Hour
	maxMonitorChainDepth   = 6
	maxActiveMonitors      = 32
	monitorFireGraceWindow = time.Hour
)

// monitorInfo is the tool result of a Monitor of either kind. A command Monitor reports the
// process; a timer reports its schedule and whether it carries a command of its own.
func monitorInfo(row sqlc.Monitor) MonitorInfo {
	info := MonitorInfo{
		Wait:            row.WaitFor == 1,
		ID:              "schedule-" + row.ID,
		Type:            "reminder",
		State:           row.State,
		ChainDepth:      int(row.ChainDepth),
		CreatedAt:       row.CreatedAt,
		Outcome:         row.Outcome,
		DueAt:           row.DueAt,
		TimeZone:        row.TimeZone,
		Prompt:          row.Prompt,
		IntervalSeconds: int(row.IntervalSeconds),
		MaxRuns:         int(row.MaxRuns), Runs: int(row.Runs), ExpiresAt: row.ExpiresAt,
	}
	switch {
	case row.Kind == background.KindCommand:
		info.ID, info.Type = "command-"+row.ID, "process"
		info.Label, info.Command, info.Wake, info.Reason = row.Label, row.Command, row.Wake, row.Reason
		info.Cwd, info.OutputFile = row.Cwd, row.OutputPath
		if row.ExitStatus.Valid {
			info.ExitStatus = new(int(row.ExitStatus.Int64))
		}
	case row.EventFilter != "":
		info.Type = "event"
	case row.Command != "":
		info.Type = "check"
	}
	if info.Wait {
		info.MaxRuns = 0
		info.Runs = int(row.WaitAttempt)
		if row.Kind == "event" && row.ExpiresAt == tasksvc.NoEventDeadline {
			info.ExpiresAt = 0
			info.DueAt = 0
		}
	}
	if row.EndedAt.Valid {
		info.EndedAt = new(row.EndedAt.Int64)
	}
	return info
}

// Replay is bound to both the creating input and the Monitor type. A
// committed tool call can replay after Stop without starting work again.
func (s *Service) monitorToolSource(ctx context.Context, q *sqlc.Queries, r engine.TaskContext) (sqlc.Session, sqlc.Submission, error) {
	if s.accountTasks != nil {
		return s.accountTasks.ToolSource(ctx, q, r)
	}
	return ToolSource(ctx, q, r)
}

func (s *Service) monitorCaller(ctx context.Context, q *sqlc.Queries, r engine.TaskContext, kind string) (sqlc.Session, sqlc.Submission, *MonitorInfo, error) {
	conv, source, err := s.monitorToolSource(ctx, q, r)
	if err != nil {
		return conv, source, nil, err
	}
	prior, err := q.GetMonitorByOperationKey(ctx, r.Key)
	if err == nil {
		info := monitorInfo(prior)
		if prior.WaitCreator != "" {
			if prior.WaitCreator != source.ID || info.Type != kind {
				return conv, source, nil, ErrOperationID
			}
		} else if prior.SessionID != conv.ID || prior.SourceSubmissionID != source.ID || info.Type != kind {
			return conv, source, nil, ErrOperationID
		}
		return conv, source, &info, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return conv, source, nil, err
	}
	if !activeMonitorTarget(conv) {
		return conv, source, nil, errMonitorTarget
	}
	return conv, source, nil, CheckToolWrite(ctx, q, conv, source)
}

func (s *Service) ToolMonitorSet(ctx context.Context, r engine.TaskContext, a MonitorSetArgs) (MonitorInfo, error) {
	kind := "reminder"
	if a.Event != nil {
		kind = "event"
	} else if strings.TrimSpace(a.Command) != "" {
		kind = "check"
	}
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return MonitorInfo{}, err
	}
	defer func() { _ = tx.Rollback() }()
	conv, source, replay, err := s.monitorCaller(ctx, q, r, kind)
	if err != nil {
		return MonitorInfo{}, err
	}
	if s.accountTasks != nil && a.Command != "" {
		if _, err := s.hostMonitorGrant(ctx, q, conv, source.ID, r.AccountGrant); err != nil {
			return MonitorInfo{}, err
		}
	}
	if replay != nil {
		return *replay, nil
	}
	now := s.now()
	var params sqlc.CreateMonitorParams
	if a.Wait {
		var t sqlc.Task
		if a.TaskID != "" {
			t, err = tasksvc.Lookup(ctx, q, conv.UserID, a.TaskID)
		} else {
			t, err = q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: source.ID, SessionID: conv.ID})
		}
		if err != nil {
			return MonitorInfo{}, err
		}
		actor, err := tasksvc.BotForInput(ctx, q, conv, source)
		if err != nil {
			return MonitorInfo{}, err
		}
		role, err := tasksvc.CanAct(ctx, q, actor, ToolInput(source, s.UserOrigin), t)
		if err != nil {
			return MonitorInfo{}, err
		}
		creator := source.ID
		switch role {
		case tasksvc.RoleManager:
			if a.Command != "" {
				return MonitorInfo{}, tasksvc.ErrForbidden
			}
			conv, source, err = waitTarget(ctx, q, t)
			if err != nil {
				return MonitorInfo{}, err
			}
		case tasksvc.RoleDelivery:
			if conv.ID != t.ResponsibleSessionID.Int64 || t.Status != tasksvc.StatusInProgress {
				return MonitorInfo{}, tasksvc.ErrForbidden
			}
		case tasksvc.RoleNone:
			return MonitorInfo{}, tasksvc.ErrForbidden
		}
		params, err = waitParams(a, now)
		if err != nil {
			return MonitorInfo{}, err
		}
		params.WaitCreator = creator
	} else if e := a.Event; e != nil {
		if dreaming, err := InDream(ctx, q, conv); err != nil || dreaming || conv.ParentID.Valid {
			return MonitorInfo{}, cmp.Or(err, errMonitorTarget)
		}
		wait := tasksvc.Wait{Namespace: e.Namespace, Type: e.EventType, Revision: e.Revision, Deadline: e.DeadlineAt, Object: tasksvc.Object{Type: e.ObjectType, Key: e.ObjectKey}}
		if !wait.ValidMonitor(now.UnixMilli()) {
			return MonitorInfo{}, tasksvc.ErrInvalid
		}
		filter, err := json.Marshal(e)
		if err != nil {
			return MonitorInfo{}, err
		}
		params = sqlc.CreateMonitorParams{
			DueAt: e.DeadlineAt, ExpiresAt: e.DeadlineAt, MaxRuns: 1, TimeZone: "UTC", CheckEnv: "{}",
			EventFilter: string(filter), Prompt: e.EventType + " · " + e.ObjectType + " " + e.ObjectKey + " @ " + e.Revision,
		}
	} else {
		params, err = monitorSchedule(a, now)
	}
	if err != nil {
		return MonitorInfo{}, err
	}
	params.OperationKey, params.CreatedAt = r.Key, now.UnixMilli()
	ledger := tasksvc.NewLedger(q)
	info, err := s.registerMonitor(ctx, q, ledger, conv, source, params)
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

func monitorSchedule(a MonitorSetArgs, now time.Time) (sqlc.CreateMonitorParams, error) {
	if strings.TrimSpace(a.Prompt) == "" {
		return sqlc.CreateMonitorParams{}, errors.New("monitor_create requires non-empty prompt")
	}
	if (a.At == "" && a.DelaySeconds <= 0) || (a.At != "" && a.DelaySeconds > 0) {
		return sqlc.CreateMonitorParams{}, errors.New("monitor_create requires exactly one of at or delaySeconds")
	}
	tz := cmp.Or(strings.TrimSpace(a.TimeZone), "UTC")
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return sqlc.CreateMonitorParams{}, fmt.Errorf("invalid timeZone %q: %w", tz, err)
	}

	var dueAt time.Time
	if a.DelaySeconds > int(maxMonitorHorizon/time.Second) {
		return sqlc.CreateMonitorParams{}, errors.New("monitor delay exceeds 7 days")
	}
	if a.DelaySeconds > 0 {
		dueAt = now.Add(time.Duration(a.DelaySeconds) * time.Second)
	} else {
		dueAt, err = parseMonitorTimestamp(a.At, loc)
		if err != nil {
			return sqlc.CreateMonitorParams{}, err
		}
	}
	delay := dueAt.Sub(now)
	if delay < minMonitorDelay {
		return sqlc.CreateMonitorParams{}, fmt.Errorf("monitor delay must be at least %d seconds", int(minMonitorDelay.Seconds()))
	}
	if delay > maxMonitorHorizon {
		return sqlc.CreateMonitorParams{}, fmt.Errorf("monitor due time cannot exceed %d days", int(maxMonitorHorizon/(24*time.Hour)))
	}

	maxRuns := cmp.Or(a.MaxRuns, 1)
	if maxRuns < 1 || maxRuns > 100 || len(a.Command) > 8192 {
		return sqlc.CreateMonitorParams{}, errors.New("monitor allows 1–100 runs and an 8192-byte command")
	}
	script := strings.TrimSpace(a.Command)
	if a.Env != nil && script == "" {
		return sqlc.CreateMonitorParams{}, errors.New("env requires a check command")
	}
	var checkVault int64
	if a.Vault {
		if script == "" {
			return sqlc.CreateMonitorParams{}, errors.New("vault requires a check command")
		}
		checkVault = 1
	}
	checkEnv, err := json.Marshal(a.Env)
	if err != nil {
		return sqlc.CreateMonitorParams{}, fmt.Errorf("encode monitor env: %w", err)
	}
	if (maxRuns == 1 && a.IntervalSeconds != 0) || (maxRuns > 1 && (a.IntervalSeconds < 60 || a.IntervalSeconds > 604800)) {
		return sqlc.CreateMonitorParams{}, errors.New("set intervalSeconds (60–604800) only for multiple runs")
	}
	var expiresAt int64
	if a.ExpiresAt != "" {
		expires, err := parseMonitorTimestamp(a.ExpiresAt, loc)
		if err != nil {
			return sqlc.CreateMonitorParams{}, err
		}
		if !expires.After(dueAt) || expires.Sub(now) > maxMonitorHorizon {
			return sqlc.CreateMonitorParams{}, errors.New("monitor expiry must be after its first check and within 7 days")
		}
		expiresAt = expires.UnixMilli()
	} else if maxRuns > 1 || script != "" {
		if delay >= maxMonitorHorizon {
			return sqlc.CreateMonitorParams{}, errors.New("first check must precede the 7-day expiry")
		}
		expiresAt = now.Add(maxMonitorHorizon).UnixMilli()
	}

	return sqlc.CreateMonitorParams{
		DueAt: dueAt.UnixMilli(), TimeZone: tz, Prompt: a.Prompt, Command: script, CheckEnv: string(checkEnv), CheckVault: checkVault,
		IntervalSeconds: int64(a.IntervalSeconds), MaxRuns: int64(maxRuns), ExpiresAt: expiresAt,
	}, nil
}

func (s *Service) registerMonitor(ctx context.Context, q *sqlc.Queries, ledger *tasksvc.Ledger, conv sqlc.Session, source sqlc.Submission, params sqlc.CreateMonitorParams) (MonitorInfo, error) {
	rootRequestID, chainDepth, err := s.monitorChain(ctx, q, source)
	if err != nil {
		return MonitorInfo{}, err
	}
	projectTarget, err := monitorProject(ctx, q, conv)
	if err != nil {
		return MonitorInfo{}, err
	}
	if project, ok := engine.CLIProjectForTool(ctx); params.Command != "" && ok {
		// Persist the session selection for the normal check at fire time.
		// An alias is not an exact match for the pinned directory.
		sameProject := projectTarget.RunnerID == project.RunnerID && (projectTarget.Cwd == project.Cwd || projectTarget.Cwd == "" && project.DefaultWorkspace)
		if !sameProject {
			return MonitorInfo{}, errors.New("monitor check target does not match this CLI turn; select the canonical project path and set the check in the next turn")
		}
	}
	if err := checkMonitorCapacity(ctx, q, conv.ID); err != nil {
		return MonitorInfo{}, err
	}
	params.ID, params.BotID, params.SessionID = uuid.NewV7().String(), conv.BotID, conv.ID
	params.SourceSubmissionID, params.RootRequestID, params.ChainDepth = source.ID, rootRequestID, chainDepth
	params.TargetExecutionID, params.TargetRunnerID = conv.ExecutionID.Int64, projectTarget.RunnerID
	params.TargetRunnerRevision, params.TargetCwd = projectTarget.Revision, projectTarget.Cwd
	params.UpdatedAt = params.CreatedAt
	created, err := q.CreateMonitor(ctx, params)
	if err != nil {
		return MonitorInfo{}, err
	}
	if created != 1 {
		return MonitorInfo{}, ErrOperationID
	}
	if params.EventFilter != "" {
		if err := q.MatchSourceMonitors(ctx, sqlc.MatchSourceMonitorsParams{BotID: conv.BotID, Now: params.CreatedAt}); err != nil {
			return MonitorInfo{}, err
		}
	}
	row, err := q.GetMonitor(ctx, params.ID)
	if err != nil {
		return MonitorInfo{}, err
	}
	if row.WaitFor == 1 {
		if _, err := ledger.ReconcileReceipt(ctx, source.ID, params.CreatedAt); err != nil {
			return MonitorInfo{}, err
		}
	}
	return monitorInfo(row), nil
}

func (s *Service) ToolMonitorList(ctx context.Context, r engine.TaskContext) ([]MonitorInfo, error) {
	conv, _, err := s.monitorToolSource(ctx, s.q, r)
	if err != nil {
		return nil, err
	}
	return s.listMonitors(ctx, conv.ID)
}

func (s *Service) ToolMonitorStop(ctx context.Context, r engine.TaskContext, id string) (MonitorInfo, error) {
	conv, source, err := s.monitorToolSource(ctx, s.q, r)
	if err != nil {
		return MonitorInfo{}, err
	}
	if err := CheckToolWrite(ctx, s.q, conv, source); err != nil {
		return MonitorInfo{}, err
	}
	if s.accountTasks != nil {
		if strings.HasPrefix(id, "command-") {
			if _, err := s.q.AccountAdminEpoch(ctx, conv.UserID); err != nil {
				return MonitorInfo{}, ErrNotFound
			}
			return s.stopMonitor(ctx, conv.BotID, conv.ID, id)
		}
		return s.StopUserMonitor(ctx, conv.UserID, conv.BotID, conv.ID, id)
	}
	return s.stopMonitor(ctx, conv.BotID, conv.ID, id)
}

// ListMonitors returns active and recent Monitors of a session.
func (s *Service) ListMonitors(ctx context.Context, botID string, sessionID int64) ([]MonitorInfo, error) {
	if _, err := botSession(ctx, s.q, botID, sessionID); err != nil {
		return nil, err
	}
	return s.listMonitors(ctx, sessionID)
}

func (s *Service) listMonitors(ctx context.Context, sessionID int64) ([]MonitorInfo, error) {
	rows, err := s.q.ListMonitorsBySession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	out := make([]MonitorInfo, len(rows))
	for i, row := range rows {
		out[i] = monitorInfo(row)
	}
	return out, nil
}

var ErrProcessStateUnknown = errors.New("cannot verify the identity of this process after Dex crashed; check it manually before stopping it")

// MonitorCommandDetail returns the literal command and, for a Process, a bounded tail of recent
// output masked against the Bot's Vault secrets.
func (s *Service) MonitorCommandDetail(ctx context.Context, botID string, sessionID int64, id string) (string, string, error) {
	if key, ok := strings.CutPrefix(id, "command-"); ok && s.background != nil {
		conv, err := s.nonDreamSession(ctx, botID, sessionID)
		if err != nil {
			return "", "", err
		}
		command, output, err := s.background.CommandDetail(ctx, sessionID, key)
		if errors.Is(err, background.ErrNotFound) {
			return "", "", ErrNotFound
		}
		if err != nil {
			return "", "", err
		}
		if output != "" {
			switch {
			case s.engine != nil:
				output, err = s.engine.MaskVault(ctx, botID, output)
			case s.accountTasks != nil && s.accountTasks.MaskVault != nil:
				output, err = s.accountTasks.MaskVault(ctx, conv, output)
			}
			if err != nil {
				return "", "", err
			}
		}
		return command, output, nil
	}
	command, err := s.MonitorCommand(ctx, botID, sessionID, id)
	return command, "", err
}

// MonitorCommand returns only the literal command after the caller authorizes the Session.
func (s *Service) MonitorCommand(ctx context.Context, botID string, sessionID int64, id string) (string, error) {
	if key, ok := strings.CutPrefix(id, "command-"); ok && s.background != nil {
		if _, err := botSession(ctx, s.q, botID, sessionID); err != nil {
			return "", err
		}
		text, err := s.background.CommandText(ctx, sessionID, key)
		if errors.Is(err, background.ErrNotFound) {
			return "", ErrNotFound
		}
		return text, err
	}
	key, ok := strings.CutPrefix(id, "schedule-")
	if !ok {
		return "", ErrNotFound
	}
	row, err := s.q.GetMonitor(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if row.SessionID != sessionID || row.BotID != botID || row.Kind == background.KindCommand || row.Command == "" {
		return "", ErrNotFound
	}
	return row.Command, nil
}

// StopMonitor dispatches an authorized Session's opaque Monitor ID to its owner.
func (s *Service) StopMonitor(ctx context.Context, botID string, sessionID int64, id string) (MonitorInfo, error) {
	return s.stopMonitor(ctx, botID, sessionID, id)
}

func (s *Service) stopMonitor(ctx context.Context, botID string, sessionID int64, id string) (MonitorInfo, error) {
	if key, ok := strings.CutPrefix(id, "schedule-"); ok {
		return s.cancelMonitor(ctx, "", botID, sessionID, key)
	}
	key, ok := strings.CutPrefix(id, "command-")
	if !ok || s.background == nil {
		return MonitorInfo{}, ErrNotFound
	}
	if _, err := botSession(ctx, s.q, botID, sessionID); err != nil {
		return MonitorInfo{}, err
	}
	row, err := s.background.Stop(ctx, sessionID, key)
	switch {
	case errors.Is(err, background.ErrNotFound):
		return MonitorInfo{}, ErrNotFound
	case errors.Is(err, background.ErrInvalid) && row.State == background.StateUnknown:
		return MonitorInfo{}, ErrProcessStateUnknown
	case err != nil:
		return MonitorInfo{}, err
	}
	s.activityChanged()
	return monitorInfo(row), nil
}

// StopUserMonitor cancels a quiet wait without accessing a host process.
func (s *Service) StopUserMonitor(ctx context.Context, user, botID string, sessionID int64, id string) (MonitorInfo, error) {
	key, ok := strings.CutPrefix(id, "schedule-")
	if !ok {
		return MonitorInfo{}, ErrNotFound
	}
	return s.cancelMonitor(ctx, user, botID, sessionID, key)
}

func (s *Service) cancelMonitor(ctx context.Context, user, botID string, sessionID int64, monitorID string) (MonitorInfo, error) {
	unlock, err := s.lockSession(ctx, sessionID)
	if err != nil {
		return MonitorInfo{}, err
	}
	defer unlock()
	s.admissionMu.RLock()
	defer s.admissionMu.RUnlock()
	if s.leaseUntil.Load() != 0 {
		return MonitorInfo{}, engine.ErrMaintenance
	}
	row, err := s.q.GetMonitor(ctx, monitorID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (row.SessionID != sessionID || row.BotID != botID || row.Kind == background.KindCommand)) {
		return MonitorInfo{}, ErrNotFound
	}
	if err != nil {
		return MonitorInfo{}, err
	}
	var withdrawn []string
	if user == "" {
		events, err := s.q.ListPendingMonitorEvents(ctx, row.ID)
		if err != nil {
			return MonitorInfo{}, err
		}
		ref := engine.Ref{BotID: botID, ID: row.TargetExecutionID}
		for _, id := range events {
			if ref.ID != 0 {
				outcome, err := s.engine.Withdraw(ctx, ref, id)
				if err != nil {
					return MonitorInfo{}, err
				}
				if outcome == engine.Placed {
					continue
				}
			}
			withdrawn = append(withdrawn, id)
		}
	}
	// Commit only after native withdrawal. A failed write can retry against the same request IDs.
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return MonitorInfo{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if user != "" {
		if err := s.authorizeQuietMonitor(ctx, q, user, row); err != nil {
			return MonitorInfo{}, err
		}
	}
	now := s.now().UnixMilli()
	for _, id := range withdrawn {
		if _, err := q.WithdrawSubmission(ctx, sqlc.WithdrawSubmissionParams{ID: id, Now: sql.NullInt64{Int64: now, Valid: true}}); err != nil {
			return MonitorInfo{}, err
		}
	}
	changed, err := q.CancelMonitor(ctx, sqlc.CancelMonitorParams{ID: row.ID, SessionID: sessionID, UpdatedAt: now})
	if err != nil {
		return MonitorInfo{}, err
	}
	var ledger *tasksvc.Ledger
	if changed > 0 && row.WaitFor == 1 {
		ledger = tasksvc.NewLedger(q)
		if _, err := ledger.ReconcileReceipt(ctx, row.SourceSubmissionID, now); err != nil {
			return MonitorInfo{}, err
		}
	}
	row, err = q.GetMonitor(ctx, monitorID)
	if err != nil {
		return MonitorInfo{}, err
	}
	if err := tx.Commit(); err != nil {
		return MonitorInfo{}, err
	}
	s.tasks.Notify(ledger)
	s.signal(sessionID)
	s.activityChanged()
	return monitorInfo(row), nil
}

func parseMonitorTimestamp(raw string, loc *time.Location) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, raw, loc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid monitor timestamp %q (use RFC3339 or YYYY-MM-DDTHH:MM:SS)", raw)
}

var errMonitorTarget = errors.New("monitor target is no longer valid")
var errMonitorHostUnavailable = errors.New("host command execution is unavailable for this Monitor")

func activeMonitorTarget(c sqlc.Session) bool {
	return c.ExecutionID.Valid && c.AbortPending == 0
}

func monitorProject(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (ScheduledProject, error) {
	bot, err := q.GetBot(ctx, c.BotID)
	var p ScheduledProject
	if err == nil {
		p, err = scheduledProject(runner.WithSession(ctx, c.ID), q, bot, c.RunnerID, c.Cwd)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return p, errMonitorTarget
	}
	return p, err
}

func monitorTarget(ctx context.Context, q *sqlc.Queries, row sqlc.Monitor) (sqlc.Session, error) {
	c, err := botSession(ctx, q, row.BotID, row.SessionID)
	if errors.Is(err, ErrNotFound) {
		return c, errMonitorTarget
	}
	if err != nil {
		return c, err
	}
	if !activeMonitorTarget(c) {
		return c, errMonitorTarget
	}
	project, err := monitorProject(ctx, q, c)
	if err != nil {
		return c, err
	}
	if row.TargetExecutionID != 0 && (c.ExecutionID.Int64 != row.TargetExecutionID || project.Cwd != row.TargetCwd || project.RunnerID != row.TargetRunnerID || project.Revision != row.TargetRunnerRevision) {
		return c, errMonitorTarget
	}
	if scoped, err := deliveryScope(ctx, q, c, row.SourceSubmissionID); err != nil {
		return c, err
	} else if scoped {
		t, err := q.TaskForScopedReceipt(ctx, row.SourceSubmissionID)
		if errors.Is(err, sql.ErrNoRows) {
			return c, errMonitorTarget
		}
		if err != nil {
			return c, err
		}
		if current, ok, err := tasksvc.DeliveryTask(ctx, q, c.ID); err != nil {
			return c, err
		} else if !ok || current.ID != t.ID {
			return c, errMonitorTarget
		}
	}
	return c, nil
}

func checkMonitorCapacity(ctx context.Context, q *sqlc.Queries, sessionID int64) error {
	active, err := q.CountActiveMonitors(ctx, sessionID)
	if err != nil {
		return err
	}
	if active >= maxActiveMonitors {
		return fmt.Errorf("session already has %d active Monitors", maxActiveMonitors)
	}
	return nil
}

// Follow command receipts to the first non-command source. Schedule rows already record depth.
func (s *Service) monitorChain(ctx context.Context, q *sqlc.Queries, source sqlc.Submission) (string, int64, error) {
	return s.monitorChainFrom(ctx, q, source, 0)
}

func (s *Service) monitorChainFrom(ctx context.Context, q *sqlc.Queries, source sqlc.Submission, hop int64) (string, int64, error) {
	if hop > maxMonitorChainDepth {
		return "", 0, errMonitorTarget
	}
	if source.Source == db.SourceTask {
		var payload tasksvc.WakePayload
		if err := json.Unmarshal([]byte(source.Content), &payload); err != nil {
			return "", 0, err
		}
		root, depth := source.ID, int64(1)
		for _, item := range payload.Items {
			if item.CauseID == "" {
				continue
			}
			candidate, d, err := s.taskCause(ctx, q, source, item, hop)
			if err != nil {
				return "", 0, err
			}
			if d >= depth {
				root, depth = candidate, d
			}
		}
		if depth+hop > maxMonitorChainDepth {
			return "", 0, errMonitorTarget
		}
		return root, depth, nil
	}

	var depth int64
	for depth+hop <= maxMonitorChainDepth {
		if s.ownerInput(source) {
			return source.ID, depth, nil
		}
		if source.Source == db.SourceWake && source.SourceKey.String == source.ID {
			if strings.HasPrefix(source.ID, "background:") {
				command, err := processForWake(ctx, q, source.ID)
				if err != nil {
					return "", 0, err
				}
				if command.SessionID != source.SessionID {
					return "", 0, errMonitorTarget
				}
				source, err = q.GetSubmission(ctx, command.SourceSubmissionID)
				if err != nil {
					return "", 0, err
				}
				depth++
				continue
			}
			prior, err := monitorForEvent(ctx, q, source.ID)
			if err == nil && prior.SessionID == source.SessionID {
				depth += prior.ChainDepth + 1
				if depth+hop <= maxMonitorChainDepth {
					return prior.RootRequestID, depth, nil
				}
				break
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return "", 0, err
			}
		}
		depth++
		if depth+hop <= maxMonitorChainDepth {
			return source.ID, depth, nil
		}
	}
	return "", 0, fmt.Errorf("wake chain depth limit (%d) reached; wait for user input before setting a Monitor or starting a Process", maxMonitorChainDepth)
}

func monitorForEvent(ctx context.Context, q *sqlc.Queries, eventID string) (sqlc.Monitor, error) {
	key, ok := strings.CutPrefix(eventID, "monitor:")
	if !ok {
		return sqlc.Monitor{}, sql.ErrNoRows
	}
	id, _, ok := strings.Cut(key, ":")
	if !ok {
		return sqlc.Monitor{}, sql.ErrNoRows
	}
	return q.GetMonitor(ctx, id)
}

func isMonitorEvent(request string) bool {
	return strings.HasPrefix(request, "monitor:")
}

func authorizeWake(ctx context.Context, q *sqlc.Queries, source sqlc.Submission, ref engine.Ref) error {
	if strings.HasPrefix(source.ID, "background:") {
		row, err := processForWake(ctx, q, source.ID)
		if err != nil {
			return err
		}
		if row.SessionID != source.SessionID {
			return errMonitorTarget
		}
		return nil
	}
	row, err := monitorForEvent(ctx, q, source.ID)
	if err != nil {
		return err
	}
	if row.State == "cancelled" || source.SessionID != row.SessionID || row.BotID != ref.BotID || (row.TargetExecutionID != 0 && row.TargetExecutionID != ref.ID) {
		return errMonitorTarget
	}
	_, err = monitorTarget(ctx, q, row)
	return err
}
