package account

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/session"
)

type SessionLocation struct {
	Runner, Cwd                  string
	ExpectedRunner, ExpectedHost *string
	SwitchRunner                 bool
}

type runnerGrant struct {
	ID, Enrollment string
}

func sessionRunnerGrant(ctx context.Context, q *sqlc.Queries, s sqlc.Session) (runnerGrant, error) {
	if s.RunnerID == "" {
		return runnerGrant{}, nil
	}
	enrollment, err := q.AccountSessionRunnerEnrollment(ctx, s.ID)
	if err != nil || enrollment == "" {
		return runnerGrant{}, err
	}
	return runnerGrant{ID: s.RunnerID, Enrollment: enrollment}, nil
}

func workspaceKey(s sqlc.Session, grant runnerGrant) sqlc.AccountRunnerWorkspaceParams {
	return sqlc.AccountRunnerWorkspaceParams{UserID: s.UserID, BotID: s.BotID, RunnerID: grant.ID, RunnerEnrollment: grant.Enrollment}
}

func saveRunnerWorkspace(ctx context.Context, q *sqlc.Queries, key sqlc.AccountRunnerWorkspaceParams, path string) error {
	return q.SetAccountRunnerWorkspace(ctx, sqlc.SetAccountRunnerWorkspaceParams{
		UserID: key.UserID, BotID: key.BotID, RunnerID: key.RunnerID, RunnerEnrollment: key.RunnerEnrollment, Cwd: path,
	})
}

func (g runnerGrant) check(ctx context.Context, q *sqlc.Queries, owner string) error {
	if g.Enrollment == "" {
		return nil
	}
	current, err := runner.PersonalEnrollment(ctx, q, owner, g.ID)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, runner.ErrRunnerCredential) || errors.Is(err, runner.ErrRunnerQuarantined) {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	if current != g.Enrollment {
		return ErrDenied
	}
	return nil
}

func (c *Chat) SetSessionLocation(ctx context.Context, machines *runner.Runners, bot string, id int64, location SessionLocation) error {
	selected := strings.TrimSpace(location.Runner)
	if location.SwitchRunner && (selected == "" || selected == runner.LocalID) {
		return ErrDenied
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	prev, err := c.readSession(ctx, bot, id)
	if err != nil {
		return err
	}
	ref, authorize, err := c.authorizeSessionLocation(ctx, prev, location.SwitchRunner)
	if err != nil {
		return err
	}
	previousBinding, err := sessionRunnerGrant(ctx, c.q, prev)
	if err != nil {
		return err
	}
	if !location.SwitchRunner {
		if previousBinding.Enrollment == "" {
			return ErrDenied
		}
		selected = prev.RunnerID
	}
	if (location.ExpectedRunner != nil && *location.ExpectedRunner != prev.RunnerID) ||
		(location.ExpectedHost != nil && *location.ExpectedHost != selected) {
		return engine.ErrBusy
	}
	digest, err := runner.PersonalEnrollment(ctx, c.q, c.user, selected)
	if errors.Is(err, runner.ErrRunnerCredential) {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	pinned := runnerGrant{ID: selected, Enrollment: digest}
	path, err := machines.ResolvePersonalProject(ctx, c.user, selected, digest, location.Cwd)
	if err != nil {
		return err
	}
	key := workspaceKey(prev, pinned)
	var newWorkspace string
	if _, err := c.q.AccountRunnerWorkspace(ctx, key); errors.Is(err, sql.ErrNoRows) {
		newWorkspace, err = machines.CreatePersonalWorkspace(ctx, c.user, selected, digest, ref.BotID)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	return c.writeControl(ctx, func(q *sqlc.Queries) error {
		if err := authorize(ctx, q); err != nil {
			return err
		}
		personal, err := q.IsPersonalAccountSession(ctx, sqlc.IsPersonalAccountSessionParams{SessionID: id, UserID: c.user})
		if err != nil {
			return err
		}
		if !personal {
			return ErrDenied
		}
		if err := pinned.check(ctx, q, c.user); err != nil {
			return err
		}
		if newWorkspace != "" {
			if err := saveRunnerWorkspace(ctx, q, key, newWorkspace); err != nil {
				return err
			}
		}
		n, err := q.SetAccountSessionLocation(ctx, sqlc.SetAccountSessionLocationParams{
			UserID: c.user, ID: id, BotID: bot, SwitchRunner: location.SwitchRunner,
			NewRunner: selected, NewCwd: path,
			PreviousRunner: prev.RunnerID, PreviousCwd: prev.Cwd, PreviousEnrollment: previousBinding.Enrollment,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return session.ErrRunnerLocked
		}
		return q.SaveAccountSessionRunnerEnrollment(ctx, sqlc.SaveAccountSessionRunnerEnrollmentParams{
			SessionID: id, RunnerEnrollment: digest,
		})
	})
}

// authorizeSessionLocation also allows an unused Session to select its first
// personal Runner before it has a model. An existing model must be authorized.
func (c *Chat) authorizeSessionLocation(ctx context.Context, s sqlc.Session, bind bool) (engine.Ref, func(context.Context, *sqlc.Queries) error, error) {
	ref, input, err := c.actionInput(ctx, c.q, s)
	if err == nil {
		return ref, func(ctx context.Context, q *sqlc.Queries) error {
			return authorizeChatModel(ctx, q, c.user, ref.BotID, input.Model, input.ChatGrant)
		}, nil
	}
	if !errors.Is(err, ErrDenied) || !bind || s.RunnerID != "" {
		return ref, nil, err
	}
	ref, input, err = c.sessionInput(ctx, c.q, s)
	if err != nil {
		return ref, nil, err
	}
	if input.Model != (engine.ModelRef{}) {
		return ref, nil, ErrDenied
	}
	key := sqlc.AccountBotAccessParams{UserID: c.user, RuntimeID: ref.BotID}
	version, err := c.q.AccountBotAccess(ctx, key)
	if err != nil {
		return ref, nil, cliScopeError(err)
	}
	return ref, func(ctx context.Context, q *sqlc.Queries) error {
		current, err := q.AccountBotAccess(ctx, key)
		if err != nil {
			return cliScopeError(err)
		}
		if current != version {
			return ErrDenied
		}
		saved, err := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{UserID: c.user, BotID: s.BotID, SessionID: s.ID})
		if err != nil {
			return err
		}
		_, effective, err := c.sessionInput(ctx, q, saved)
		if err == nil && (effective.Model != (engine.ModelRef{}) || saved.RunnerID != "") {
			return ErrDenied
		}
		return err
	}, nil
}

// ResetRunner replaces the caller's default workspace on their Main Session's
// personal Runner after the account's Harness becomes idle.
func (c *Chat) ResetRunner(ctx context.Context, machines *runner.Runners, bot string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	main, err := c.q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{UserID: c.user, BotID: bot, ChannelKey: session.MainKey})
	if err != nil {
		return err
	}
	binding, err := sessionRunnerGrant(ctx, c.q, main)
	if err != nil {
		return err
	}
	if binding.Enrollment == "" {
		return ErrDenied
	}
	ref, input, err := c.actionInput(ctx, c.q, main)
	if err != nil {
		return err
	}
	return c.bots.ResetBot(ctx, ref.BotID, func(ctx context.Context) error {
		if err := input.BeforeAdmission(ctx); err != nil {
			return err
		}
		fresh, err := machines.CreatePersonalWorkspace(ctx, c.user, binding.ID, binding.Enrollment, ref.BotID)
		if err != nil {
			return err
		}
		return c.writeControl(ctx, func(q *sqlc.Queries) error {
			if err := authorizeChatModel(ctx, q, c.user, ref.BotID, input.Model, input.ChatGrant); err != nil {
				return err
			}
			return saveRunnerWorkspace(ctx, q, workspaceKey(main, binding), fresh)
		})
	})
}
