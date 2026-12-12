package session

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"maps"
	"time"

	"github.com/recally-io/dex/internal/background"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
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
	row, err := s.background.Start(ctx, background.StartParams{
		CallKey: r.Key, BotID: conv.BotID, SessionID: conv.ID, SourceRequestID: r.SourceRequestID,
		Command: a.Command, Wake: a.Wake, Timeout: time.Duration(a.Timeout) * time.Second, Cwd: a.Cwd,
		DefaultCwd: defaultCwd, Label: a.Label, RunnerID: a.RunnerID, Env: env,
		InheritEnv: a.InheritEnv, EnvKind: a.EnvKind, OutputDir: a.OutputDir, MaskOutput: a.MaskOutput,
	})
	if err != nil {
		return MonitorInfo{}, err
	}
	// A stop can run between the check above and the stored row: it lists no command, and the new
	// command would run on. The row exists now, so a stop that commits later lists it. If the stop
	// committed before, the source is no longer live: end the command at once.
	if _, err := liveSource(ctx, s.q, r); err != nil {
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
