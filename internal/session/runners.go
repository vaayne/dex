package session

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
)

var (
	// ErrRunnerInvalid is a session environment that does not exist or that a session cannot
	// select.
	ErrRunnerInvalid = errors.New("invalid session Runner")
	// ErrRunnerLocked is an environment change of a session that has started. Use Fork.
	ErrRunnerLocked = errors.New("the Runner of a session is set before its first message")
)

// SessionRunner uses the same Project location as input admission for every tool call.
func (s *Service) SessionRunner(ctx context.Context, ref engine.Ref) (string, error) {
	conv, err := s.q.GetSessionByExecution(ctx, sqlc.GetSessionByExecutionParams{BotID: ref.BotID, ExecutionID: sql.NullInt64{Int64: ref.ID, Valid: true}})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if conv.ProjectID.Valid {
		p, err := projectContext(ctx, s.q, conv)
		if err != nil {
			return "", err
		}
		if err := inheritLocation(&conv, p); err != nil {
			return "", err
		}
	}
	return conv.RunnerID, nil
}

// checkRunner resolves and validates an explicit selection without opening the environment.
// It returns the canonical Runner ID (LocalID or a saved Runner's ID), or empty when ref is empty.
func checkRunner(ctx context.Context, q *sqlc.Queries, ref string) (string, error) {
	return validRunner(runner.ResolveRunner(ctx, q, ref))
}

func validRunner(res runner.Resolved, err error) (string, error) {
	if err != nil {
		if errors.Is(err, runner.ErrNotFound) || errors.Is(err, runner.ErrAmbiguous) {
			return "", fmt.Errorf("%w: %w", ErrRunnerInvalid, err)
		}
		return "", err
	}
	if res.ID == "" {
		return "", nil
	}
	if res.Kind == runner.KindLocal {
		return runner.LocalID, nil
	}
	if !runner.IsRegisteredKind(res.Kind) {
		return "", fmt.Errorf("%w: %s has unsupported Runner kind %s", ErrRunnerInvalid, res.Name, res.Kind)
	}
	return res.ID, nil
}

func effectiveRunner(id string) string { return cmp.Or(id, runner.LocalID) }

// ScheduledWorkdir pins a directory to one revision of its effective Runner.
// It contains no connection details. Only probes outside the writer open a Runner.
type ScheduledWorkdir struct {
	RunnerID, Cwd string
	Revision      int64
	Name          string
	Kind          runner.Kind
}

func scheduledWorkdir(ctx context.Context, q *sqlc.Queries, runnerID, cwd string) (ScheduledWorkdir, error) {
	p := ScheduledWorkdir{RunnerID: effectiveRunner(runnerID), Cwd: cwd}
	if p.RunnerID == runner.LocalID {
		return p, nil
	}
	env, err := q.GetRunner(ctx, p.RunnerID)
	if err != nil {
		return p, err
	}
	p.Revision, p.Name, p.Kind = env.UpdatedAt, env.Name, runner.Kind(env.Kind)
	return p, nil
}

// SetRunner selects the Runner before the first message. An empty selection restores
// the Project location or the runtime workspace. A path cannot move between machines.
func (s *Service) SetRunner(ctx context.Context, botID string, id int64, runnerID string) (Session, error) {
	return s.SetRunnerWorkdir(ctx, botID, id, runnerID, "", nil)
}

// SetRunnerWorkdir resolves the working directory on the target before taking the writer.
// The transaction checks the resolved location again before saving.
func (s *Service) SetRunnerWorkdir(ctx context.Context, botID string, id int64, runnerID, path string, machineID *string) (Session, error) {
	release, err := s.enterNative(botID)
	if err != nil {
		return Session{}, fmt.Errorf("%w: %w", engine.ErrBusy, err)
	}
	defer release()
	current, err := s.nonDreamSession(ctx, botID, id)
	if err != nil {
		return Session{}, err
	}
	if isolatedEventSession(current.ChannelKey) {
		return Session{}, eventScopeError()
	}
	if runnerID != current.RunnerID {
		runnerID, err = checkRunner(ctx, s.q, runnerID)
		if err != nil {
			return Session{}, err
		}
	}
	original := current
	before, err := editTarget(ctx, s.q, current)
	if err != nil {
		return Session{}, err
	}
	if before.taskID != "" && runnerID != before.RunnerID {
		return Session{}, ErrRunnerLocked
	}
	var target workdirEdit
	if path != "" || machineID != nil {
		if before.taskID == "" {
			current.RunnerID, current.Cwd = runnerID, ""
		}
		target, err = editTarget(ctx, s.q, current)
		if err != nil {
			return Session{}, err
		}
		if machineID != nil && *machineID != target.RunnerID {
			return Session{}, errLocationChanged
		}
		path, err = s.engine.ResolveWorkdirPath(ctx, botID, target.RunnerID, path)
		if err != nil {
			return Session{}, err
		}
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return Session{}, err
	}
	defer func() { _ = tx.Rollback() }()
	conv, err := botSession(ctx, q, botID, id)
	if err != nil {
		return Session{}, err
	}
	if dreaming, err := InDream(ctx, q, conv); err != nil || dreaming {
		return Session{}, cmp.Or(err, ErrNotFound)
	}
	_, err = validRunner(runner.ResolveID(ctx, q, runnerID))
	if err != nil {
		return Session{}, err
	}
	checked, err := editTarget(ctx, q, conv)
	if err != nil {
		return Session{}, err
	}
	if before != checked {
		return Session{}, errLocationChanged
	}
	if before.taskID != "" {
		if path != "" || machineID != nil {
			if err := s.saveWorkdir(ctx, q, botID, id, original.RunnerID, path, before, engine.TaskContext{}); err != nil {
				return Session{}, err
			}
		}
	} else {
		n, err := q.SetSessionRunner(ctx, sqlc.SetSessionRunnerParams{RunnerID: runnerID, ID: id, BotID: botID})
		if err != nil {
			return Session{}, err
		}
		if n == 0 && (conv.RunnerID != runnerID || path != "") {
			return Session{}, ErrRunnerLocked
		}
		if n > 0 && (path != "" || machineID != nil) {
			if err := s.saveWorkdir(ctx, q, botID, id, runnerID, path, target, engine.TaskContext{}); err != nil {
				return Session{}, err
			}
		}
		if n > 0 && conv.ParentID.Valid && path == "" && machineID == nil {
			if err := q.SetSessionLocationExplicit(ctx, sqlc.SetSessionLocationExplicitParams{ID: id, BotID: botID, RunnerID: runnerID, WorkdirExplicit: 1}); err != nil {
				return Session{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return Session{}, err
	}
	s.Changes.Publish(change.TopicSessions, change.TopicAutomations, change.TopicBoard)
	return s.Get(ctx, botID, id)
}
