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

// SessionRunner returns the explicit execution environment of the session ref, or empty when
// it follows its bot. The engine calls it for each tool call. A native conversation without a
// stored session follows its bot: session stores the execution ID before the first input, so no
// tool of a session runs before its row exists.
func (s *Service) SessionRunner(ctx context.Context, ref engine.Ref) (string, error) {
	conv, err := s.q.GetSessionByExecution(ctx, sqlc.GetSessionByExecutionParams{BotID: ref.BotID, ExecutionID: sql.NullInt64{Int64: ref.ID, Valid: true}})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return conv.RunnerID, nil
}

// checkRunner resolves and validates an explicit selection without opening the environment.
// It returns the canonical Runner ID (LocalID or a saved Runner's ID), or empty when ref is empty.
func checkRunner(ctx context.Context, q *sqlc.Queries, ref string) (string, error) {
	res, err := runner.ResolveRunner(ctx, q, ref)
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

// effectiveRunner is the environment that a session with selection id runs in: id, or the
// environment of the bot for an empty id.
func effectiveRunner(bot sqlc.Bot, id string) string {
	return cmp.Or(id, bot.RunnerID, runner.LocalID)
}

// effectiveCwd is the working directory of a session with project cwd and Runner selection
// runnerID. A session that follows its bot (empty runnerID) inherits the workdir path of the bot
// when it has no project of its own. A session with an explicit Runner keeps its own project,
// even when it names the Runner of the bot workdir.
func effectiveCwd(bot sqlc.Bot, runnerID, cwd string) string {
	if runnerID == "" {
		return cmp.Or(cwd, bot.Cwd)
	}
	return cwd
}

// ScheduledProject pins a directory to one revision of its effective Runner.
// It contains no connection details. Only probes outside the writer open a Runner.
type ScheduledProject struct {
	RunnerID, Cwd string
	Revision      int64
	Name          string
	Kind          runner.Kind
}

func scheduledProject(ctx context.Context, q *sqlc.Queries, bot sqlc.Bot, runnerID, cwd string) (ScheduledProject, error) {
	p := ScheduledProject{RunnerID: effectiveRunner(bot, runnerID), Cwd: effectiveCwd(bot, runnerID, cwd)}
	if err := runner.CheckRunnerAccess(ctx, q, bot.ID, p.RunnerID); err != nil {
		return p, err
	}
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

// SetRunner selects the execution environment of a session before its first message. An empty
// runnerID makes the session follow its bot. The selection clears the project of the session,
// because a path of one environment means nothing in another.
func (s *Service) SetRunner(ctx context.Context, botID string, id int64, runnerID string) (Session, error) {
	return s.SetRunnerProject(ctx, botID, id, runnerID, "", nil)
}

// SetRunnerProject resolves the project on the target before taking the writer.
// The admission fence keeps the Bot default stable during resolution.
func (s *Service) SetRunnerProject(ctx context.Context, botID string, id int64, runnerID, path string, machineID *string) (Session, error) {
	ctx = runner.WithSession(ctx, id)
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
	var target ScheduledProject
	if path != "" || machineID != nil {
		runnerID, err = checkRunner(ctx, s.q, runnerID)
		if err != nil {
			return Session{}, err
		}
		target, err = projectTarget(ctx, s.q, botID, runnerID)
		if err != nil {
			return Session{}, err
		}
		if machineID != nil && *machineID != target.RunnerID {
			return Session{}, errLocationChanged
		}
		path, err = s.engine.ResolveProjectPath(ctx, botID, runnerID, path)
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
	runnerID, err = checkRunner(ctx, q, runnerID)
	if err != nil {
		return Session{}, err
	}
	bot, err := q.GetBot(ctx, botID)
	if err != nil {
		return Session{}, err
	}
	if err := runner.CheckRunnerAccess(ctx, q, botID, effectiveRunner(bot, runnerID)); err != nil {
		return Session{}, err
	}
	n, err := q.SetSessionRunner(ctx, sqlc.SetSessionRunnerParams{RunnerID: runnerID, ID: id, BotID: botID})
	if err != nil {
		return Session{}, err
	}
	if n == 0 && (conv.RunnerID != runnerID || path != "") {
		return Session{}, ErrRunnerLocked
	}
	if path != "" {
		if err := saveProject(ctx, q, botID, id, runnerID, path, target); err != nil {
			return Session{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Session{}, err
	}
	s.Changes.Publish(change.TopicSessions, change.TopicAutomations)
	return s.Get(ctx, botID, id)
}

func checkSessionDelegation(ctx context.Context, q *sqlc.Queries, caller string, target sqlc.Session) error {
	bot, err := q.GetBot(ctx, target.BotID)
	if err != nil {
		return err
	}
	return runner.CheckRunnerAccess(ctx, q, caller, effectiveRunner(bot, target.RunnerID))
}
