package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/recally-io/dex/internal/background"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	tasksvc "github.com/recally-io/dex/internal/task"
)

const (
	minMonitorDelay        = 60 * time.Second
	maxMonitorHorizon      = 7 * 24 * time.Hour
	maxMonitorChainDepth   = 6
	maxActiveMonitors      = 32
	monitorFireGraceWindow = time.Hour
)

func monitorInfo(row sqlc.Monitor) MonitorInfo {
	info := MonitorInfo{
		ID:              "schedule-" + row.ID,
		Type:            "reminder",
		DueAt:           row.DueAt,
		TimeZone:        row.TimeZone,
		Prompt:          row.Prompt,
		State:           row.State,
		ChainDepth:      int(row.ChainDepth),
		CreatedAt:       row.CreatedAt,
		IntervalSeconds: int(row.IntervalSeconds),
		MaxRuns:         int(row.MaxRuns), Runs: int(row.Runs), ExpiresAt: row.ExpiresAt, Outcome: row.Outcome,
	}
	if row.CheckCommand != "" {
		info.Type = "check"
	}
	if row.State != "scheduled" {
		info.EndedAt = &row.UpdatedAt
	}
	return info
}

func (s *Service) ToolMonitorSet(ctx context.Context, r engine.TaskContext, a MonitorSetArgs) (MonitorInfo, error) {
	if strings.TrimSpace(a.Prompt) == "" {
		return MonitorInfo{}, errors.New("monitor_create requires non-empty prompt")
	}
	if (a.At == "" && a.DelaySeconds <= 0) || (a.At != "" && a.DelaySeconds > 0) {
		return MonitorInfo{}, errors.New("monitor_create requires exactly one of at or delaySeconds")
	}
	conv, err := s.toolCaller(ctx, r)
	if err != nil {
		return MonitorInfo{}, err
	}

	s.monitorMu.Lock()
	defer s.monitorMu.Unlock()
	if existing, err := s.q.GetMonitorByOperationKey(ctx, r.Key); err == nil {
		return monitorInfo(existing), nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return MonitorInfo{}, err
	}

	tz := cmp.Or(strings.TrimSpace(a.TimeZone), "UTC")
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return MonitorInfo{}, fmt.Errorf("invalid timeZone %q: %w", tz, err)
	}
	now := s.now()
	var dueAt time.Time
	if a.DelaySeconds > int(maxMonitorHorizon/time.Second) {
		return MonitorInfo{}, errors.New("monitor delay exceeds 7 days")
	}
	if a.DelaySeconds > 0 {
		dueAt = now.Add(time.Duration(a.DelaySeconds) * time.Second)
	} else {
		dueAt, err = parseMonitorTimestamp(a.At, loc)
		if err != nil {
			return MonitorInfo{}, err
		}
	}
	delay := dueAt.Sub(now)
	if delay < minMonitorDelay {
		return MonitorInfo{}, fmt.Errorf("monitor delay must be at least %d seconds", int(minMonitorDelay.Seconds()))
	}
	if delay > maxMonitorHorizon {
		return MonitorInfo{}, fmt.Errorf("monitor due time cannot exceed %d days", int(maxMonitorHorizon/(24*time.Hour)))
	}

	maxRuns := cmp.Or(a.MaxRuns, 1)
	if maxRuns < 1 || maxRuns > 100 || len(a.CheckCommand) > 8192 {
		return MonitorInfo{}, errors.New("monitor allows 1–100 runs and an 8192-byte check command")
	}
	script := strings.TrimSpace(a.CheckCommand)
	if a.Env != nil && script == "" {
		return MonitorInfo{}, errors.New("env requires a check command")
	}
	var checkVault int64
	if a.Vault {
		if script == "" {
			return MonitorInfo{}, errors.New("vault requires a check command")
		}
		checkVault = 1
	}
	checkEnv, err := json.Marshal(a.Env)
	if err != nil {
		return MonitorInfo{}, fmt.Errorf("encode monitor env: %w", err)
	}
	if (maxRuns == 1 && a.IntervalSeconds != 0) || (maxRuns > 1 && (a.IntervalSeconds < 60 || a.IntervalSeconds > 604800)) {
		return MonitorInfo{}, errors.New("set intervalSeconds (60–604800) only for multiple runs")
	}
	var expiresAt int64
	if a.ExpiresAt != "" {
		expires, err := parseMonitorTimestamp(a.ExpiresAt, loc)
		if err != nil {
			return MonitorInfo{}, err
		}
		if !expires.After(dueAt) || expires.Sub(now) > maxMonitorHorizon {
			return MonitorInfo{}, errors.New("monitor expiry must be after its first check and within 7 days")
		}
		expiresAt = expires.UnixMilli()
	} else if maxRuns > 1 || script != "" {
		if delay >= maxMonitorHorizon {
			return MonitorInfo{}, errors.New("first check must precede the 7-day expiry")
		}
		expiresAt = now.Add(maxMonitorHorizon).UnixMilli()
	}

	var bound TaskToolScope
	if conv.ScopeRole != "" && script != "" {
		args, effect, err := taskEffect(a.CheckCommand, a)
		if err != nil {
			return MonitorInfo{}, err
		}
		bound, _, err = s.resolveTaskToolScope(ctx, r, args, effect)
		if err != nil {
			return MonitorInfo{}, err
		}
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return MonitorInfo{}, err
	}
	defer func() { _ = tx.Rollback() }()
	conv, err = q.GetSession(ctx, conv.ID)
	if err != nil {
		return MonitorInfo{}, err
	}
	if !activeMonitorTarget(conv) || conv.ExecutionID.Int64 != r.ConversationID {
		return MonitorInfo{}, errMonitorTarget
	}
	source, err := q.GetSubmission(ctx, r.SourceRequestID)
	if err != nil {
		return MonitorInfo{}, err
	}
	if source.SessionID != conv.ID || source.Reason.String == "stopped" || source.Reason.String == "withdrawn" {
		return MonitorInfo{}, errMonitorTarget
	}
	if conv.ScopeRole != "" {
		if conv.ScopeRole != tasksvc.RoleDelivery || a.Vault || len(a.Env) > 0 {
			return MonitorInfo{}, ErrTaskConflict
		}
		if _, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: source.ID, SessionID: conv.ID}); err != nil {
			return MonitorInfo{}, err
		}
		if script != "" {
			if err := claimTaskEffect(ctx, q, r, "monitor_create", bound); err != nil {
				return MonitorInfo{}, err
			}
		}
	}

	rootRequestID, chainDepth, err := s.monitorChain(ctx, q, source)
	if err != nil {
		return MonitorInfo{}, err
	}
	targetEnv, targetRev, err := monitorRunner(ctx, q, conv)
	if err != nil {
		return MonitorInfo{}, err
	}
	if project, ok := engine.AcpProjectForTool(ctx); script != "" && ok && conv.ScopeRole == "" {
		// Persist the session selection for the normal check at fire time.
		// An alias is not an exact match for the pinned directory.
		sameProject := conv.Cwd == project.Cwd || conv.Cwd == "" && project.DefaultWorkspace
		if targetEnv != project.RunnerID {
			return MonitorInfo{}, errAcpToolRunner
		}
		if !sameProject {
			return MonitorInfo{}, errors.New("monitor check target does not match this ACP turn; select the canonical project path and set the check in the next turn")
		}
	}
	if err := checkMonitorCapacity(ctx, q, conv.ID); err != nil {
		return MonitorInfo{}, err
	}
	id := uuid.NewV7().String()
	nowMs := now.UnixMilli()
	created, err := q.CreateMonitor(ctx, sqlc.CreateMonitorParams{
		ID:                   id,
		OperationKey:         r.Key,
		BotID:                conv.BotID,
		SessionID:            conv.ID,
		RootRequestID:        rootRequestID,
		SourceSubmissionID:   source.ID,
		ChainDepth:           chainDepth,
		DueAt:                dueAt.UnixMilli(),
		TimeZone:             tz,
		Prompt:               a.Prompt,
		CreatedAt:            nowMs,
		UpdatedAt:            nowMs,
		CheckCommand:         script,
		CheckEnv:             string(checkEnv),
		CheckVault:           checkVault,
		IntervalSeconds:      int64(a.IntervalSeconds),
		MaxRuns:              int64(maxRuns),
		ExpiresAt:            expiresAt,
		TargetExecutionID:    conv.ExecutionID.Int64,
		TargetRunnerID:       targetEnv,
		TargetRunnerRevision: targetRev,
		TargetCwd:            conv.Cwd,
	})
	if err != nil {
		return MonitorInfo{}, err
	}
	var row sqlc.Monitor
	if created == 0 {
		row, err = q.GetMonitorByOperationKey(ctx, r.Key)
	} else {
		row, err = q.GetMonitor(ctx, id)
	}
	if err != nil {
		return MonitorInfo{}, err
	}
	if err := tx.Commit(); err != nil {
		return MonitorInfo{}, err
	}
	return monitorInfo(row), nil
}

func (s *Service) ToolMonitorList(ctx context.Context, r engine.TaskContext) ([]MonitorInfo, error) {
	conv, err := s.toolCaller(ctx, r)
	if err != nil {
		return nil, err
	}
	return s.listMonitors(ctx, conv.ID)
}

func (s *Service) ToolMonitorStop(ctx context.Context, r engine.TaskContext, id string) (MonitorInfo, error) {
	conv, err := s.toolCaller(ctx, r)
	if err != nil {
		return MonitorInfo{}, err
	}
	if key, ok := strings.CutPrefix(id, "event-"); ok {
		return s.stopEventMonitor(ctx, conv.BotID, conv.ID, key, &r)
	}
	return s.StopMonitor(ctx, conv.BotID, conv.ID, id)
}

// ListMonitors returns active and recent Monitors of a session.
func (s *Service) ListMonitors(ctx context.Context, botID string, sessionID int64) ([]MonitorInfo, error) {
	if _, err := s.Get(ctx, botID, sessionID); err != nil {
		return nil, err
	}
	return s.listMonitors(ctx, sessionID)
}

func (s *Service) listMonitors(ctx context.Context, sessionID int64) ([]MonitorInfo, error) {
	rows, err := s.q.ListMonitorsBySession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	commands, err := s.q.ListBackgroundCommands(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	active := make([]MonitorInfo, 0, len(rows)+len(commands))
	var unknown, ended []MonitorInfo
	for _, row := range commands {
		m := processInfo(row)
		switch m.State {
		case "starting", "running":
			active = append(active, m)
		case "unknown":
			unknown = append(unknown, m)
		default:
			ended = append(ended, m)
		}
	}
	for _, row := range rows {
		m := monitorInfo(row)
		if m.State == "scheduled" {
			active = append(active, m)
		} else {
			ended = append(ended, m)
		}
	}
	events, err := s.q.ListEventMonitors(ctx, sql.NullInt64{Int64: sessionID, Valid: true})
	if err != nil {
		return nil, err
	}
	for _, row := range events {
		m := eventMonitorInfo(row.TaskWait, row.ResolvedAt, s.now().UnixMilli())
		if m.State == "scheduled" {
			active = append(active, m)
		} else {
			ended = append(ended, m)
		}
	}
	slices.SortStableFunc(ended, func(a, b MonitorInfo) int { return cmp.Compare(b.completionTime(), a.completionTime()) })
	return append(append(active, unknown...), ended[:min(3, len(ended))]...), nil
}

func (m MonitorInfo) completionTime() int64 {
	if m.EndedAt != nil {
		return *m.EndedAt
	}
	return m.CreatedAt
}

var ErrProcessStateUnknown = errors.New("cannot verify the identity of this process after Dex crashed; check it manually before stopping it")

// MonitorCommand returns only the literal command after the caller authorizes the Session.
func (s *Service) MonitorCommand(ctx context.Context, botID string, sessionID int64, id string) (string, error) {
	if key, ok := strings.CutPrefix(id, "command-"); ok && s.background != nil {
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
	if row.SessionID != sessionID || row.BotID != botID || row.CheckCommand == "" {
		return "", ErrNotFound
	}
	return row.CheckCommand, nil
}

// StopMonitor dispatches an authorized Session's opaque Monitor ID to its owner.
func (s *Service) StopMonitor(ctx context.Context, botID string, sessionID int64, id string) (MonitorInfo, error) {
	if key, ok := strings.CutPrefix(id, "event-"); ok {
		return s.stopEventMonitor(ctx, botID, sessionID, key, nil)
	}
	if key, ok := strings.CutPrefix(id, "schedule-"); ok {
		return s.cancelMonitor(ctx, botID, sessionID, key)
	}
	key, ok := strings.CutPrefix(id, "command-")
	if !ok || s.background == nil {
		return MonitorInfo{}, ErrNotFound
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
	return processInfo(row), nil
}

func (s *Service) cancelMonitor(ctx context.Context, botID string, sessionID int64, monitorID string) (MonitorInfo, error) {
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
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (row.SessionID != sessionID || row.BotID != botID)) {
		return MonitorInfo{}, ErrNotFound
	}
	if err != nil {
		return MonitorInfo{}, err
	}
	conv, err := s.q.GetSession(ctx, sessionID)
	if err != nil {
		return MonitorInfo{}, err
	}
	events, err := s.q.ListPendingMonitorEvents(ctx, row.ID)
	if err != nil {
		return MonitorInfo{}, err
	}
	ref := engine.Ref{BotID: botID, ID: cmp.Or(row.TargetExecutionID, conv.ExecutionID.Int64)}
	var withdrawn []string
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
	// Commit only after native withdrawal. A failed write can retry against the same request IDs.
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return MonitorInfo{}, err
	}
	defer func() { _ = tx.Rollback() }()
	now := s.now().UnixMilli()
	for _, id := range withdrawn {
		if _, err := q.WithdrawSubmission(ctx, sqlc.WithdrawSubmissionParams{ID: id, Now: sql.NullInt64{Int64: now, Valid: true}}); err != nil {
			return MonitorInfo{}, err
		}
	}
	if _, err := q.CancelMonitor(ctx, sqlc.CancelMonitorParams{ID: row.ID, SessionID: sessionID, UpdatedAt: now}); err != nil {
		return MonitorInfo{}, err
	}
	row, err = q.GetMonitor(ctx, monitorID)
	if err != nil {
		return MonitorInfo{}, err
	}
	if err := tx.Commit(); err != nil {
		return MonitorInfo{}, err
	}
	s.signal(sessionID)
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

func activeMonitorTarget(c sqlc.Session) bool {
	return c.ExecutionID.Valid && c.AbortPending == 0
}

func monitorRunner(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (string, int64, error) {
	bot, err := q.GetBot(ctx, c.BotID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, errMonitorTarget
	}
	if err != nil {
		return "", 0, err
	}
	id := effectiveRunner(bot, c.RunnerID)
	if id == "local" {
		return id, 0, nil
	}
	env, err := q.GetRunner(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, errMonitorTarget
	}
	return id, env.UpdatedAt, err
}

func monitorTarget(ctx context.Context, q *sqlc.Queries, row sqlc.Monitor) (sqlc.Session, error) {
	c, err := q.GetSession(ctx, row.SessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return c, errMonitorTarget
	}
	if err != nil {
		return c, err
	}
	if c.BotID != row.BotID || !activeMonitorTarget(c) {
		return c, errMonitorTarget
	}
	id, rev, err := monitorRunner(ctx, q, c)
	if err != nil {
		return c, err
	}
	// Rows from the upgrade predate this binding. They keep the original session selection.
	if row.TargetExecutionID != 0 && (c.ExecutionID.Int64 != row.TargetExecutionID || c.Cwd != row.TargetCwd || id != row.TargetRunnerID || rev != row.TargetRunnerRevision) {
		return c, errMonitorTarget
	}
	if c.ScopeRole != "" {
		t, err := q.TaskForScopedReceipt(ctx, row.SourceSubmissionID)
		if errors.Is(err, sql.ErrNoRows) {
			return c, errMonitorTarget
		}
		if err != nil || t.ID != c.ScopeTaskID.String || t.Generation != c.ScopeGeneration {
			return c, errors.Join(errMonitorTarget, err)
		}
		if row.CheckCommand != "" {
			claim, err := q.TaskApprovalForCall(ctx, row.OperationKey)
			if err != nil {
				return c, errors.Join(errMonitorTarget, err)
			}
			a, err := approvalOf(claim)
			enrollment, enrErr := q.GetRunnerCredential(ctx, id)
			if enrErr != nil && !errors.Is(enrErr, sql.ErrNoRows) {
				return c, enrErr
			}
			if err != nil || a.Scope == nil || a.Scope.Runner != id || a.Scope.RunnerRevision != rev || a.Scope.Enrollment != enrollment ||
				a.Scope.Selection != c.Cwd || a.Scope.Project == "" || a.Scope.Workspace == "" || a.Scope.TaskID != t.ID || a.Scope.Generation != t.Generation {
				return c, errMonitorTarget
			}
		}
	}

	return c, nil
}

func checkMonitorCapacity(ctx context.Context, q *sqlc.Queries, sessionID int64) error {
	scheduled, err := q.CountScheduledMonitors(ctx, sessionID)
	if err != nil {
		return err
	}
	commands, err := q.ListRunningBackgroundIDs(ctx, sessionID)
	if err != nil {
		return err
	}
	if scheduled+int64(len(commands)) >= maxActiveMonitors {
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
	if source.Kind == "task_wake" {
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
		if source.Kind == "message" && s.ownerOrigin(source.Origin) {
			return source.ID, depth, nil
		}
		if source.Kind == "wake" && source.SourceKey.String == source.ID {
			if event, ok := strings.CutPrefix(source.ID, "background:"); ok {
				id, _, _ := strings.Cut(event, ":")
				command, err := q.GetBackgroundCommand(ctx, id)
				if err != nil {
					return "", 0, err
				}
				if command.SessionID != source.SessionID {
					return "", 0, errMonitorTarget
				}
				source, err = q.GetSubmission(ctx, command.SourceRequestID)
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

// authorizeMonitor rechecks a follow-up immediately before native admission.
func (s *Service) authorizeMonitor(ctx context.Context, caller engine.TaskContext) error {
	source, err := s.q.GetSubmission(ctx, caller.SourceRequestID)
	if err != nil {
		return err
	}
	// A user request is not a monitor event just because its ID uses the prefix.
	if source.Kind != "wake" || source.SourceKey.String != source.ID {
		return nil
	}
	row, err := monitorForEvent(ctx, s.q, source.ID)
	if err != nil {
		return err
	}
	if row.State == "cancelled" || source.Status != "pending" || source.SessionID != row.SessionID || row.BotID != caller.BotID {
		return errMonitorTarget
	}
	conv, err := monitorTarget(ctx, s.q, row)
	if err != nil {
		return err
	}
	if conv.ExecutionID.Int64 != caller.ConversationID {
		return errMonitorTarget
	}
	return nil
}
