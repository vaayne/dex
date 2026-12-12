package session

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"time"

	"github.com/recally-io/dex/internal/background"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
	tasksvc "github.com/recally-io/dex/internal/task"
)

// ConfigureBackground sets the manager that runs the background commands of sessions. Call it
// before the service runs.
func (s *Service) ConfigureBackground(m *background.Manager) { s.background = m }

// WakeSession admits the inputs that a background command stored for a session.
func (s *Service) WakeSession(sessionID int64) {
	s.activityChanged()
	s.signal(sessionID)
	s.Wake()
}

func (s *Service) ToolProcessStart(ctx context.Context, r engine.TaskContext, a ProcessStartArgs) (MonitorInfo, error) {
	if s.background == nil {
		return MonitorInfo{}, errors.New("background commands are unavailable")
	}
	conv, err := s.toolCaller(ctx, r)
	if err != nil {
		return MonitorInfo{}, err
	}
	// Starting a Process can prepare remote output before the starting row exists.
	release, err := s.enterNative(conv.BotID)
	if err != nil {
		return MonitorInfo{}, err
	}
	defer release()
	s.monitorMu.Lock()
	defer s.monitorMu.Unlock()
	source, err := liveSource(ctx, s.q, r)
	if err != nil {
		return MonitorInfo{}, err
	}
	if existing, err := s.q.GetBackgroundCommandByKey(ctx, r.Key); err == nil {
		return processInfo(existing), nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return MonitorInfo{}, err
	}
	if _, _, err := s.monitorChain(ctx, s.q, source); err != nil {
		return MonitorInfo{}, err
	}
	if err := checkMonitorCapacity(ctx, s.q, conv.ID); err != nil {
		return MonitorInfo{}, err
	}
	env := make(map[string]string, len(a.BaseEnv)+len(a.Env))
	maps.Copy(env, a.BaseEnv)
	maps.Copy(env, a.Env)
	defaultCwd := cmp.Or(conv.Cwd, a.Workspace)
	if project, ok := engine.AcpProjectForTool(ctx); ok {
		if err := checkAcpToolRunner(ctx, s.q, conv, project.RunnerID); err != nil {
			return MonitorInfo{}, err
		}
		defaultCwd = project.Cwd
	}
	params := background.StartParams{
		CallKey: r.Key, BotID: conv.BotID, SessionID: conv.ID, SourceRequestID: r.SourceRequestID,
		Command: a.Command, Wake: a.Wake, Timeout: time.Duration(a.Timeout) * time.Second, Cwd: a.Cwd,
		DefaultCwd: defaultCwd, Label: a.Label, RunnerID: a.RunnerID, Env: env,
		InheritEnv: a.InheritEnv, EnvKind: a.EnvKind, OutputDir: a.OutputDir, MaskOutput: a.MaskOutput,
	}
	var scoped *TaskToolScope
	if conv.ScopeRole != "" {
		if a.Vault || len(a.Env) > 0 || a.Cwd != "" || a.Wake == "lines" || a.MaskOutput != nil && a.MaskOutput(a.Command) != a.Command {
			return MonitorInfo{}, ErrTaskConflict
		}
		args, effect, err := taskEffect(a.Command, a)
		if err != nil {
			return MonitorInfo{}, err
		}
		binding, kind, err := s.resolveTaskToolScope(ctx, r, args, effect)
		if err != nil || effectiveRunnerForProcess(a.RunnerID) != binding.Runner {
			return MonitorInfo{}, errors.Join(ErrTaskConflict, err)
		}
		scoped = &binding
		params.Claim = func(ctx context.Context, q *sqlc.Queries) error {
			return claimTaskEffect(ctx, q, r, "monitor_create", binding)
		}
		params.Check = func(ctx context.Context) error {
			current, _, err := s.resolveTaskToolScope(ctx, r, args, effect)
			if current != binding {
				return errors.Join(errMonitorTarget, err)
			}
			return err
		}
		params.Env, params.InheritEnv = nil, false
		params.RunnerID, params.EnvKind = binding.Runner, kind
		params.Cwd, params.DefaultCwd, params.Workspace = binding.Project, binding.Project, binding.Workspace
		if binding.Enrollment != "" {
			ctx = runner.RequireEnrollment(ctx, binding.Enrollment)
		}
	}
	row, err := s.background.Start(ctx, params)

	if err != nil {
		return MonitorInfo{}, err
	}
	// A stop can run between the check above and the stored row: it lists no command, and the new
	// command would run on. The row exists now, so a stop that commits later lists it. If the stop
	// committed before, the source is no longer live: end the command at once.
	_, err = liveSource(ctx, s.q, r)
	if scoped != nil {
		err = errors.Join(err, params.Check(ctx))
	}
	if err != nil {
		if _, stopErr := s.background.Stop(context.WithoutCancel(ctx), conv.ID, row.ID); stopErr != nil {
			err = errors.Join(err, stopErr)
		}
		return MonitorInfo{}, err
	}
	return processInfo(row), nil
}

func processInfo(row sqlc.BackgroundCommand) MonitorInfo {
	info := MonitorInfo{
		Type: "process", ID: "command-" + row.ID, Label: row.Label, Command: row.Command, Wake: row.Wake, State: row.State, Reason: row.Reason,
		Cwd: row.Cwd, OutputFile: row.OutputPath, CreatedAt: row.ProcessStartedAt,
	}
	if row.ExitStatus.Valid {
		info.ExitStatus = new(int(row.ExitStatus.Int64))
	}
	if row.EndedAt.Valid {
		info.EndedAt = new(row.EndedAt.Int64)
	}
	return info
}

// stopBackground ends the background commands of the sessions that a stop ended. A command that
// ends on its own at the same moment can still wake its session once: the stop already withdrew
// the inputs that existed.
func (s *Service) stopBackground(ctx context.Context, sessions []int64) {
	if s.background == nil {
		return
	}
	for _, id := range sessions {
		if err := s.background.StopSession(ctx, id); err != nil {
			slog.Error("stop background commands", "chat", id, "err", err)
		}
	}
}

func effectiveRunnerForProcess(id string) string { return cmp.Or(id, "local") }

// FinishTaskProcess replaces raw callbacks for a scoped Process. An active
// waiter already observes the result and settlement will reconcile its turn.
func FinishTaskProcess(ctx context.Context, q *sqlc.Queries, row sqlc.BackgroundCommand, waiter bool, output string, now int64) (bool, int64, error) {
	conv, err := q.GetSession(ctx, row.SessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return true, 0, nil
	}
	if err != nil || conv.ScopeRole == "" {
		return false, 0, err
	}
	if waiter || row.Reason == "stop" {
		return true, 0, nil
	}
	ledger := tasksvc.NewLedger(q)
	if row.Wake == background.WakeNone {
		t, err := q.TaskForScopedReceipt(ctx, row.SourceRequestID)
		if errors.Is(err, sql.ErrNoRows) {
			return true, 0, nil
		}
		if err != nil {
			return true, 0, err
		}
		return true, t.ResponsibleSessionID.Int64, ledger.ReconcileReceipt(ctx, row.SourceRequestID, now)
	}
	target, err := ledger.QueueTerminal(ctx, row.SourceRequestID, tasksvc.WakeItem{
		Reason: tasksvc.WakeProcessEnded, CauseID: "background:" + row.ID + ":end", Output: fmt.Sprintf("Process %s; exit=%d (known=%t); reason=%s\n%s", row.State, row.ExitStatus.Int64, row.ExitStatus.Valid, row.Reason, output),
	}, now)
	return true, target, err
}
