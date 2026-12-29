package account

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/task"
)

type SessionLocation struct {
	Runner, Cwd                  string
	ExpectedRunner, ExpectedHost *string
	SwitchRunner                 bool
}

type runnerGrant struct {
	ID, Enrollment string
	HostEpoch      string `json:",omitempty"`
	HostRevision   string `json:",omitempty"`
	TaskID         string `json:",omitempty"`
	TaskGeneration int64  `json:",omitempty"`
	TaskSessionID  int64  `json:",omitempty"`
}

// taskTemporaryBinding pins an administrator's ephemeral Task Docker Runner for one authorized Session.
func taskTemporaryBinding(ctx context.Context, q *sqlc.Queries, s sqlc.Session, id string) (runnerGrant, bool, error) {
	lease, err := q.TaskRunnerLeaseByRunner(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return runnerGrant{}, false, nil
	}
	if err != nil {
		return runnerGrant{}, false, err
	}
	epoch, err := accountAdminEpoch(ctx, q, s.UserID)
	if err != nil {
		return runnerGrant{}, true, err
	}
	row, err := q.GetRunner(ctx, id)
	if err != nil {
		return runnerGrant{}, true, cliScopeError(err)
	}
	if row.OwnerID != s.UserID {
		return runnerGrant{}, true, ErrDenied
	}
	t, err := q.GetTask(ctx, lease.TaskID)
	if err != nil {
		return runnerGrant{}, true, cliScopeError(err)
	}
	if t.UserID != s.UserID || t.Generation != lease.Generation {
		return runnerGrant{}, true, ErrDenied
	}
	ok, err := q.TaskRunnerSessionAccess(ctx, sqlc.TaskRunnerSessionAccessParams{
		TargetID: id, BotID: s.BotID, SessionID: s.ID,
	})
	if err != nil {
		return runnerGrant{}, true, err
	}
	if !ok {
		return runnerGrant{}, true, ErrDenied
	}
	return runnerGrant{
		ID:             id,
		HostEpoch:      strconv.FormatInt(epoch, 10),
		TaskID:         lease.TaskID,
		TaskGeneration: lease.Generation,
		TaskSessionID:  s.ID,
	}, true, nil
}

// registeredHostBinding pins an administrator's SSH or E2B Runner.
func registeredHostBinding(ctx context.Context, q *sqlc.Queries, s sqlc.Session, id string) (runnerGrant, bool, error) {
	row, err := q.GetRunner(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return runnerGrant{}, false, nil
	}
	if err != nil {
		return runnerGrant{}, false, err
	}
	if row.Kind != string(runner.KindSSH) && row.Kind != string(runner.KindE2B) {
		return runnerGrant{}, false, nil
	}
	epoch, err := accountAdminEpoch(ctx, q, s.UserID)
	if err != nil {
		return runnerGrant{}, true, err
	}
	if row.OwnerID != s.UserID {
		return runnerGrant{}, true, ErrDenied
	}
	if err := runner.CheckRunnerAccess(ctx, q, s.BotID, id); err != nil {
		return runnerGrant{}, true, err
	}
	return runnerGrant{ID: id, HostEpoch: strconv.FormatInt(epoch, 10), HostRevision: hostRunnerRevision(row)}, true, nil
}

// Only an admin's own Bot can supply an implicit host Runner.
func (c *Chat) defaultHostRunner(ctx context.Context, q *sqlc.Queries, s sqlc.Session) (runnerGrant, error) {
	return defaultHostRunnerFor(ctx, q, c.user, s)
}

func defaultHostRunnerFor(ctx context.Context, q *sqlc.Queries, user string, s sqlc.Session) (runnerGrant, error) {
	bot, err := q.GetBot(ctx, s.BotID)
	if err != nil {
		return runnerGrant{}, err
	}
	if bot.OwnerID != user {
		return runnerGrant{}, nil
	}
	if bot.RunnerID != "" && bot.RunnerID != runner.LocalID {
		if binding, found, err := registeredHostBinding(ctx, q, s, bot.RunnerID); found || err != nil {
			return binding, err
		}
		enrollment, err := runner.PersonalEnrollment(ctx, q, user, bot.RunnerID)
		return runnerGrant{ID: bot.RunnerID, Enrollment: enrollment}, cliScopeError(err)
	}
	epoch, err := accountAdminEpoch(ctx, q, user)
	if errors.Is(err, ErrDenied) {
		return runnerGrant{}, nil
	}
	if err != nil {
		return runnerGrant{}, err
	}
	return runnerGrant{ID: runner.LocalID, HostEpoch: strconv.FormatInt(epoch, 10)}, nil
}

func sessionRunnerGrant(ctx context.Context, q *sqlc.Queries, s sqlc.Session) (runnerGrant, error) {
	if s.RunnerID == "" {
		return runnerGrant{}, nil
	}
	enrollment, err := q.AccountSessionRunnerEnrollment(ctx, s.ID)
	if err != nil {
		return runnerGrant{}, err
	}
	if strings.EqualFold(s.RunnerID, runner.LocalID) {
		epoch, err := accountAdminEpoch(ctx, q, s.UserID)
		if err != nil {
			return runnerGrant{}, err
		}
		return runnerGrant{ID: runner.LocalID, Enrollment: enrollment, HostEpoch: strconv.FormatInt(epoch, 10)}, nil
	}
	if binding, found, err := registeredHostBinding(ctx, q, s, s.RunnerID); found || err != nil {
		return binding, err
	}
	if binding, found, err := taskTemporaryBinding(ctx, q, s, s.RunnerID); found || err != nil {
		return binding, err
	}
	if enrollment == "" {
		return runnerGrant{}, ErrDenied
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

func accountAdminEpoch(ctx context.Context, q *sqlc.Queries, user string) (int64, error) {
	epoch, err := q.AccountAdminEpoch(ctx, user)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrDenied
	}
	return epoch, err
}

func (g runnerGrant) check(ctx context.Context, q *sqlc.Queries, owner string) error {
	if g.ID == runner.LocalID || g.HostEpoch != "" {
		epoch, err := accountAdminEpoch(ctx, q, owner)
		if err != nil {
			return err
		}
		if g.HostEpoch != strconv.FormatInt(epoch, 10) {
			return ErrDenied
		}
	}
	if g.HostRevision != "" {
		row, err := q.GetRunner(ctx, g.ID)
		if err != nil {
			return cliScopeError(err)
		}
		if row.OwnerID != owner || hostRunnerRevision(row) != g.HostRevision {
			return ErrDenied
		}
	}
	if g.TaskID != "" {
		s, err := q.GetSession(ctx, g.TaskSessionID)
		if err != nil {
			return cliScopeError(err)
		}
		if s.UserID != owner || s.RunnerID != g.ID {
			return ErrDenied
		}
		active, found, err := taskTemporaryBinding(ctx, q, s, g.ID)
		if err != nil {
			return err
		}
		if !found || active != g {
			return ErrDenied
		}
		return nil
	}
	if g.ID == runner.LocalID || g.Enrollment == "" {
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
	if location.SwitchRunner && selected == "" {
		if _, err := accountAdminEpoch(ctx, c.q, c.user); err != nil {
			return ErrDenied
		}
	}
	if strings.EqualFold(selected, runner.LocalID) {
		selected = runner.LocalID
		if _, err := accountAdminEpoch(ctx, c.q, c.user); err != nil {
			return err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	prev, err := c.readSession(ctx, bot, id)
	if err != nil {
		return err
	}
	// A stored legacy path has no enrollment. Only an explicit first binding
	// to that same Runner can attach one, and the write still requires no work.
	bindingSession := prev
	if location.SwitchRunner && selected == prev.RunnerID && selected != runner.LocalID && !prev.ExecutionID.Valid {
		enrollment, err := c.q.AccountSessionRunnerEnrollment(ctx, prev.ID)
		if err != nil {
			return err
		}
		if enrollment == "" {
			bindingSession.RunnerID = ""
		}
	}
	allowWithoutModel := location.SwitchRunner
	if !allowWithoutModel {
		host, err := c.defaultHostRunner(ctx, c.q, bindingSession)
		if err != nil {
			return err
		}
		allowWithoutModel = host.ID == runner.LocalID
	}
	ref, authorize, err := c.authorizeSessionLocation(ctx, bindingSession, allowWithoutModel, !location.SwitchRunner)
	if err != nil {
		return err
	}
	previousBinding, err := sessionRunnerGrant(ctx, c.q, bindingSession)
	if err != nil {
		return err
	}
	previousEnrollment := previousBinding.Enrollment
	if previousBinding.TaskID != "" {
		return ErrDenied
	}
	if !location.SwitchRunner {
		if previousBinding.ID == "" {
			previousBinding, err = c.defaultHostRunner(ctx, c.q, prev)
			if err != nil {
				return err
			}
		}
		if previousBinding.Enrollment == "" && previousBinding.HostRevision == "" && previousBinding.ID != runner.LocalID {
			return ErrDenied
		}
		selected = previousBinding.ID
	}
	if (location.ExpectedRunner != nil && *location.ExpectedRunner != prev.RunnerID) ||
		(location.ExpectedHost != nil && *location.ExpectedHost != selected) {
		return engine.ErrBusy
	}
	var pinned runnerGrant
	var path, newWorkspace string
	if selected == "" {
		defaultHost, err := c.defaultHostRunner(ctx, c.q, prev)
		if err != nil {
			return err
		}
		pinned = defaultHost
		if strings.TrimSpace(location.Cwd) != "" {
			if pinned.ID == runner.LocalID {
				path, err = c.resolveLocalProject(ctx, ref.BotID, location.Cwd)
				if err != nil {
					return err
				}
			} else if pinned.HostRevision != "" && c.hostEnvs != nil {
				handle, err := c.hostEnvs.Open(ctx, bot, pinned.ID)
				if err != nil {
					return err
				}
				defer func() { _ = handle.Close(context.WithoutCancel(ctx)) }()
				path, err = runner.ResolveProjectPath(ctx, handle, location.Cwd)
				if err != nil {
					return err
				}
			}
		}
	} else if selected == runner.LocalID {
		epoch, err := accountAdminEpoch(ctx, c.q, c.user)
		if err != nil {
			return err
		}
		pinned = runnerGrant{ID: runner.LocalID, Enrollment: "local", HostEpoch: strconv.FormatInt(epoch, 10)}
		path, err = c.resolveLocalProject(ctx, ref.BotID, location.Cwd)
		if err != nil {
			return err
		}
	} else if binding, host, err := registeredHostBinding(ctx, c.q, prev, selected); err != nil {
		return err
	} else if host {
		pinned = binding
		if strings.TrimSpace(location.Cwd) != "" {
			if c.hostEnvs == nil {
				return ErrDenied
			}
			handle, err := c.hostEnvs.Open(ctx, bot, selected)
			if err != nil {
				return err
			}
			defer func() { _ = handle.Close(context.WithoutCancel(ctx)) }()
			path, err = runner.ResolveProjectPath(ctx, handle, location.Cwd)
			if err != nil {
				return err
			}
		}
	} else {
		digest, err := runner.PersonalEnrollment(ctx, c.q, c.user, selected)
		if errors.Is(err, sql.ErrNoRows) {
			if _, rErr := c.q.GetRunner(ctx, selected); errors.Is(rErr, sql.ErrNoRows) {
				return engine.ErrInvalidInput
			}
			return ErrDenied
		}
		if errors.Is(err, runner.ErrRunnerCredential) {
			return ErrDenied
		}
		if err != nil {
			return err
		}
		pinned = runnerGrant{ID: selected, Enrollment: digest}
		if strings.TrimSpace(location.Cwd) != "" {
			path, err = machines.ResolvePersonalProject(ctx, c.user, selected, digest, location.Cwd)
			if err != nil {
				return err
			}
		}
		if _, err := c.q.AccountRunnerWorkspace(ctx, workspaceKey(prev, pinned)); errors.Is(err, sql.ErrNoRows) {
			if c.user == "owner" {
				newWorkspace, err = machines.PreparePersonalWorkspace(ctx, c.user, selected, digest, ref.BotID)
			} else {
				newWorkspace, err = machines.CreatePersonalWorkspace(ctx, c.user, selected, digest, ref.BotID)
			}
			if err != nil && (!location.SwitchRunner || strings.TrimSpace(location.Cwd) != "" || !runnerSetupOffline(err)) {
				return err
			}
		} else if err != nil {
			return err
		}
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
			if location.SwitchRunner {
				return ErrDenied
			}
			if err := authorizeAutomationLocation(ctx, q, prev); err != nil {
				if delivery, active, tErr := task.ActiveDeliveryTask(ctx, q, prev.ID); tErr != nil || !active || delivery.UserID != prev.UserID || delivery.ResponsibleSessionID.Int64 != prev.ID {
					return err
				}
			}
		}
		if err := pinned.check(ctx, q, c.user); err != nil {
			return err
		}
		if newWorkspace != "" {
			if err := saveRunnerWorkspace(ctx, q, workspaceKey(prev, pinned), newWorkspace); err != nil {
				return err
			}
		}
		storedRunner, enrollment := selected, pinned.Enrollment
		if selected == "" {
			enrollment = ""
		}
		if !location.SwitchRunner {
			storedRunner, enrollment = prev.RunnerID, previousEnrollment
		}
		n, err := q.SetAccountSessionLocation(ctx, sqlc.SetAccountSessionLocationParams{
			UserID: c.user, ID: id, BotID: bot, SwitchRunner: location.SwitchRunner,
			NewRunner: storedRunner, NewCwd: path,
			PreviousRunner: prev.RunnerID, PreviousCwd: prev.Cwd, PreviousEnrollment: previousEnrollment,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return session.ErrRunnerLocked
		}
		if enrollment == "" {
			return nil
		}
		return q.SaveAccountSessionRunnerEnrollment(ctx, sqlc.SaveAccountSessionRunnerEnrollmentParams{
			SessionID: id, RunnerEnrollment: enrollment,
		})
	})
}

func (c *Chat) LocalRecentProjects(ctx context.Context, bot string) ([]string, error) {
	epoch, err := accountAdminEpoch(ctx, c.q, c.user)
	if err != nil {
		return nil, err
	}
	runtime, err := c.q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: c.user, BotID: bot})
	if err != nil {
		return nil, err
	}
	paths, err := c.q.ListAccountRecentProjects(ctx, sqlc.ListAccountRecentProjectsParams{
		UserID: c.user, BotID: bot, RunnerID: runner.LocalID,
	})
	if err != nil {
		return nil, err
	}
	projects := make([]string, 0, min(len(paths), 8))
	for _, path := range paths {
		if dir, err := c.resolveLocalProject(ctx, runtime, path); err == nil {
			projects = append(projects, dir)
			if len(projects) == 8 {
				break
			}
		}
	}
	grant := runnerGrant{ID: runner.LocalID, HostEpoch: strconv.FormatInt(epoch, 10)}
	return projects, grant.check(ctx, c.q, c.user)
}

// LocalBotProject resolves a host path for a Bot owned by the acting admin.
func (c *Chat) LocalBotProject(ctx context.Context, bot, path string) (string, error) {
	if _, err := accountAdminEpoch(ctx, c.q, c.user); err != nil {
		return "", err
	}
	row, err := c.q.GetBot(ctx, bot)
	if err != nil {
		return "", err
	}
	if row.OwnerID != c.user {
		return "", ErrDenied
	}
	runtime, err := c.q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: c.user, BotID: bot})
	if err != nil {
		return "", err
	}
	return c.resolveLocalProject(ctx, runtime, path)
}

func (c *Chat) resolveLocalProject(ctx context.Context, runtime, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	handle, err := runner.NewLocalProvider(c.dir, "").Open(ctx, runtime, runner.LocalID)
	if err != nil {
		return "", err
	}
	defer func() { _ = handle.Close(context.WithoutCancel(ctx)) }()
	project, err := runner.ResolveProjectPath(ctx, handle, raw)
	if err != nil {
		return "", err
	}
	visible, err := runner.HostDirectoryPolicy(c.root)
	if err != nil {
		return "", err
	}
	if !visible(project) {
		return "", ErrDenied
	}
	return project, nil
}

// authorizeSessionLocation also allows an unused Session to select its first
// personal Runner before it has a model. An existing model must be authorized.
func (c *Chat) authorizeSessionLocation(ctx context.Context, s sqlc.Session, bind, editProject bool) (engine.Ref, func(context.Context, *sqlc.Queries) error, error) {
	if editProject {
		if err := authorizeAutomationLocation(ctx, c.q, s); err == nil {
			runtime, err := c.q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: s.UserID, BotID: s.BotID})
			return engine.Ref{BotID: runtime, ID: s.ExecutionID.Int64}, func(ctx context.Context, q *sqlc.Queries) error {
				return authorizeAutomationLocation(ctx, q, s)
			}, err
		} else if !errors.Is(err, ErrDenied) {
			return engine.Ref{}, nil, err
		}
		if delivery, active, err := task.ActiveDeliveryTask(ctx, c.q, s.ID); err == nil && active && delivery.UserID == s.UserID && delivery.ResponsibleSessionID.Int64 == s.ID {
			runtime, err := c.q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: s.UserID, BotID: s.BotID})
			return engine.Ref{BotID: runtime, ID: s.ExecutionID.Int64}, func(ctx context.Context, q *sqlc.Queries) error {
				cur, ok, err := task.ActiveDeliveryTask(ctx, q, s.ID)
				if err != nil {
					return err
				}
				if !ok || cur.UserID != s.UserID || cur.ResponsibleSessionID.Int64 != s.ID {
					return ErrDenied
				}
				return nil
			}, err
		}
	}
	ref, input, err := c.actionInput(ctx, c.q, s)
	if err == nil {
		return ref, func(ctx context.Context, q *sqlc.Queries) error {
			return authorizeChatModel(ctx, q, c.user, ref.BotID, input.Model, input.ChatGrant)
		}, nil
	}
	if (!errors.Is(err, ErrDenied) && !errors.Is(err, session.ErrNoModel)) || !bind || s.RunnerID != "" {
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
		if err != nil {
			return err
		}
		if effective.Model != (engine.ModelRef{}) {
			return ErrDenied
		}
		if saved.RunnerID != "" {
			if saved.ExecutionID.Valid {
				return ErrDenied
			}
			enrollment, eErr := q.AccountSessionRunnerEnrollment(ctx, saved.ID)
			if eErr != nil {
				return eErr
			}
			if enrollment != "" {
				return ErrDenied
			}
		}
		return nil
	}, nil
}

func authorizeAutomationLocation(ctx context.Context, q *sqlc.Queries, conv sqlc.Session) error {
	owner, err := q.GetSessionOwner(ctx, conv.ID)
	if err != nil {
		return err
	}
	if owner.AutomationID == "" {
		return ErrDenied
	}
	if _, err := q.GetAutomation(ctx, sqlc.GetAutomationParams{ID: owner.AutomationID, UserID: conv.UserID, BotID: conv.BotID}); err != nil {
		return cliScopeError(err)
	}
	return CheckAutomationHost(ctx, q, conv.UserID, conv.BotID)
}

// ResetRunner replaces the caller's default workspace on their Main Session's
// personal Runner after the account's Harness becomes idle.
func (c *Chat) ResetRunner(ctx context.Context, machines *runner.Runners, bot string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, adminErr := accountAdminEpoch(ctx, c.q, c.user); adminErr == nil {
		row, err := c.q.GetBot(ctx, bot)
		if err != nil {
			return err
		}
		if row.OwnerID == c.user {
			if row.RunnerID == "" || row.RunnerID == runner.LocalID {
				return engine.ErrInvalidInput
			}
			host, err := c.q.GetRunner(ctx, row.RunnerID)
			if err == nil && (host.Kind == string(runner.KindE2B) || host.Kind == string(runner.KindSSH)) && host.OwnerID == c.user && c.hostEnvs != nil {
				return c.bots.ResetBot(ctx, bot, func(ctx context.Context) error {
					return c.hostEnvs.ResetBot(ctx, bot)
				})
			}
		}
	}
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
