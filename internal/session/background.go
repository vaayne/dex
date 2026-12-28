package session

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"maps"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/background"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	tasksvc "github.com/vaayne/dex/internal/task"
)

// ConfigureBackground sets the manager that runs the background commands of sessions. Call it
// before the service runs.
func (s *Service) ConfigureBackground(m *background.Manager) { s.background = m }

func (s *Service) ToolProcessStart(ctx context.Context, r engine.TaskContext, a ProcessStartArgs) (MonitorInfo, error) {
	if s.background == nil {
		return MonitorInfo{}, errors.New("background commands are unavailable")
	}
	// Starting a Process can prepare remote output before the starting row exists.
	release, err := s.enterNative(r.BotID)
	if err != nil {
		return MonitorInfo{}, err
	}
	defer release()
	conv, source, replay, err := monitorCaller(ctx, s.q, r, "process")
	if err != nil {
		return MonitorInfo{}, err
	}
	if replay != nil {
		return *replay, nil
	}
	env := make(map[string]string, len(a.BaseEnv)+len(a.Env))
	maps.Copy(env, a.BaseEnv)
	maps.Copy(env, a.Env)
	bot, err := s.q.GetBot(ctx, conv.BotID)
	if err != nil {
		return MonitorInfo{}, err
	}
	wantRunner, wantCwd := effectiveRunner(bot, conv.RunnerID), effectiveCwd(bot, conv.RunnerID, conv.Cwd)
	defaultCwd := cmp.Or(wantCwd, a.Workspace)
	if project, ok := engine.CLIProjectForTool(ctx); ok {
		defaultCwd = project.Cwd
	}
	rootRequestID, chainDepth, err := s.monitorChain(ctx, s.q, source)
	if err != nil {
		return MonitorInfo{}, err
	}
	ctx = runner.WithSession(ctx, conv.ID)
	targetRunner := cmp.Or(a.RunnerID, wantRunner)
	if err := runner.CheckRunnerAccess(ctx, s.q, conv.BotID, targetRunner); err != nil {
		return MonitorInfo{}, err
	}
	params := background.StartParams{
		OperationKey: r.Key, BotID: conv.BotID, SessionID: conv.ID, SourceSubmissionID: source.ID,
		RootRequestID: rootRequestID, ChainDepth: chainDepth,
		Command: a.Command, Wake: a.Wake, Timeout: time.Duration(a.Timeout) * time.Second, Cwd: a.Cwd,
		DefaultCwd: defaultCwd, Label: a.Label, RunnerID: a.RunnerID, Env: env,
		InheritEnv: a.InheritEnv, EnvKind: a.EnvKind, OutputDir: a.OutputDir, MaskOutput: a.MaskOutput,
	}
	params.Claim = func(ctx context.Context, q *sqlc.Queries) error {
		current, source, replay, err := monitorCaller(ctx, q, r, "process")
		if err != nil {
			return err
		}
		if replay != nil || current.ID != conv.ID {
			return errMonitorTarget
		}
		currentBot, err := q.GetBot(ctx, current.BotID)
		if err != nil {
			return err
		}
		if effectiveRunner(currentBot, current.RunnerID) != wantRunner || effectiveCwd(currentBot, current.RunnerID, current.Cwd) != wantCwd {
			return errMonitorTarget
		}
		if _, _, err := s.monitorChain(ctx, q, source); err != nil {
			return err
		}
		if err := runner.CheckRunnerAccess(runner.WithSession(ctx, current.ID), q, current.BotID, targetRunner); err != nil {
			return err
		}
		return checkMonitorCapacity(ctx, q, current.ID)
	}
	row, err := s.background.Start(ctx, params)

	if err != nil {
		return MonitorInfo{}, err
	}
	// A stop can run between the check above and the stored row: it lists no command, and the new
	// command would run on. The row exists now, so a stop that commits later lists it. If the stop
	// committed before, the source is no longer live: end the command at once.
	_, _, err = liveToolSource(ctx, s.q, r)
	if err == nil {
		err = runner.CheckRunnerAccess(ctx, s.q, conv.BotID, targetRunner)
	}
	if err != nil {
		if _, stopErr := s.background.Stop(context.WithoutCancel(ctx), conv.ID, row.ID); stopErr != nil {
			err = errors.Join(err, stopErr)
		}
		return MonitorInfo{}, err
	}
	s.activityChanged()
	return monitorInfo(row), nil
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

// StoreProcessWake routes results under the same writer as the Process.
// An exit belongs to the current Task decision. A line batch, like any
// other follow-up, stays in the originating Session and needs its scope.
func StoreProcessWake(ctx context.Context, q *sqlc.Queries, wake sqlc.CreateSessionWakeParams, terminal bool) (int64, error) {
	conv, err := q.GetSession(ctx, wake.SessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	scoped, err := deliveryScope(ctx, q, conv, wake.SourceID)
	if err != nil {
		return 0, err
	}
	if scoped {
		if terminal {
			ledger := tasksvc.NewLedger(q)
			if wake.ID == "" {
				return ledger.ReconcileReceipt(ctx, wake.SourceID, wake.CreatedAt)
			}
			return ledger.QueueTerminal(ctx, wake.SourceID, tasksvc.WakeItem{Reason: tasksvc.WakeProcessEnded, CauseID: wake.ID, Output: wake.Content}, wake.CreatedAt)
		}
		if _, err := q.TaskForScopedReceipt(ctx, wake.SourceID); errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		} else if err != nil {
			return 0, err
		}
	}
	if wake.ID == "" {
		return 0, nil
	}
	n, err := q.CreateSessionWake(ctx, wake)
	if err != nil || n == 0 {
		return 0, err
	}
	if scoped {
		if err := tasksvc.BindInput(ctx, q, wake.ID); err != nil {
			return 0, err
		}
	}
	return conv.ID, nil
}

// A saved Process can outlive its Session turn. Check the producer, not
// just the event prefix, before admitting either kind of follow-up.
func processForWake(ctx context.Context, q *sqlc.Queries, event string) (sqlc.Monitor, error) {
	key, ok := strings.CutPrefix(event, "background:")
	id, suffix, found := strings.Cut(key, ":")
	if !ok || !found || suffix == "" {
		return sqlc.Monitor{}, errMonitorTarget
	}
	row, err := q.GetMonitor(ctx, id)
	if err != nil {
		return row, err
	}
	if row.Kind != background.KindCommand || row.State == background.StateUnknown || row.Reason == "stop" || row.Wake == background.WakeNone || (suffix == "end" && !row.EndedAt.Valid) || (suffix != "end" && row.Wake != background.WakeLines) {
		return row, errMonitorTarget
	}
	return row, nil
}
