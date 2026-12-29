package account

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"maps"
	"path/filepath"

	"github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/settings"
	"github.com/vaayne/dex/internal/vault"
)

func (c *Chat) OnePassword(ctx context.Context) (settings.OnePassword, error) {
	if _, err := accountAdminEpoch(ctx, c.q, c.user); err != nil {
		return settings.OnePassword{}, err
	}
	view, err := settings.ReadOnePassword(ctx, c.q)
	if err != nil {
		return view, err
	}
	view.CLI = c.bots.OnePasswordCLI(ctx)
	return view, nil
}

func (c *Chat) SetOnePassword(ctx context.Context, input settings.OnePasswordInput) (settings.OnePassword, error) {
	err := c.writeControl(ctx, func(q *sqlc.Queries) error {
		if _, err := accountAdminEpoch(ctx, q, c.user); err != nil {
			return err
		}
		return settings.SetOnePassword(ctx, q, input)
	})
	if err != nil {
		return settings.OnePassword{}, err
	}
	return c.OnePassword(ctx)
}

type borrowedHandle struct{ runner.Handle }

func (borrowedHandle) Close(context.Context) error { return nil }

func (c *Chat) openHostHandle(ctx context.Context, botID, runnerID string) (runner.Handle, error) {
	if c.hostEnvs == nil {
		return nil, ErrDenied
	}
	row, rErr := c.q.GetRunner(ctx, runnerID)
	b, bErr := c.q.GetBot(ctx, botID)
	if rErr == nil && bErr == nil && row.Kind == string(runner.KindE2B) && b.RunnerID != runnerID {
		key := botID + "\x00" + runnerID
		c.e2bMu.Lock()
		h := c.e2bOverrides[key]
		if h != nil && !runner.LeaseExpired(h) {
			c.e2bMu.Unlock()
			return borrowedHandle{Handle: h}, nil
		}
		if h != nil {
			delete(c.e2bOverrides, key)
		}
		c.e2bMu.Unlock()
		if h != nil {
			_ = h.Close(context.WithoutCancel(ctx))
		}
		opened, err := c.hostEnvs.Open(ctx, botID, runnerID)
		if err != nil {
			return nil, err
		}
		c.e2bMu.Lock()
		if c.e2bOverrides == nil {
			c.e2bOverrides = map[string]runner.Handle{}
		}
		if existing := c.e2bOverrides[key]; existing != nil && !runner.LeaseExpired(existing) {
			c.e2bMu.Unlock()
			_ = opened.Close(context.WithoutCancel(ctx))
			return borrowedHandle{Handle: existing}, nil
		}
		c.e2bOverrides[key] = opened
		c.e2bMu.Unlock()
		return borrowedHandle{Handle: opened}, nil
	}
	return c.hostEnvs.Open(ctx, botID, runnerID)
}

func (c *Chat) openHostExecutionForRunner(ctx context.Context, call engine.TaskContext, runnerID string, extra map[string]string, all bool) (env.ExecutionEnv, vault.Snapshot, func(), error) {
	if runnerID == "" {
		return c.openHostExecution(ctx, call, extra, all)
	}
	var auth chatAuthorization
	if json.Unmarshal([]byte(call.AccountGrant), &auth) == nil {
		binding := auth.Runner
		if auth.CLI != nil {
			binding = auth.CLI.Runner
		}
		if binding.TaskID != "" && binding.ID == runnerID {
			return c.openHostExecution(ctx, call, extra, all)
		}
	}
	var snapshot vault.Snapshot
	s, err := c.q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
		RuntimeID: call.BotID, ExecutionID: sql.NullInt64{Int64: call.ConversationID, Valid: true},
	})
	if err != nil {
		return nil, snapshot, nil, err
	}
	if s.UserID != c.user || s.AbortPending != 0 {
		return nil, snapshot, nil, ErrDenied
	}
	if err := authorizeChatModel(ctx, c.q, s.UserID, call.BotID, call.AccountModel, call.AccountGrant); err != nil {
		return nil, snapshot, nil, err
	}
	var handle runner.Handle
	var execCwd string
	if runnerID == runner.LocalID {
		if _, err := accountAdminEpoch(ctx, c.q, c.user); err != nil {
			return nil, snapshot, nil, err
		}
		handle, err = runner.NewLocalProvider(c.dir, "").Open(ctx, call.BotID, runner.LocalID)
	} else if _, found, rErr := registeredHostBinding(ctx, c.q, s, runnerID); found || rErr != nil {
		if rErr != nil {
			return nil, snapshot, nil, rErr
		}
		if c.hostEnvs == nil {
			return nil, snapshot, nil, ErrDenied
		}
		handle, err = c.openHostHandle(ctx, s.BotID, runnerID)
	} else if taskBinding, found, tErr := taskTemporaryBinding(ctx, c.q, s, runnerID); found || tErr != nil {
		if tErr != nil {
			return nil, snapshot, nil, tErr
		}
		if c.hostEnvs == nil {
			return nil, snapshot, nil, ErrDenied
		}
		execCwd = s.Cwd
		if execCwd == "" {
			if cfg, cfgErr := c.q.GetTaskEphemeralConfig(ctx, taskBinding.TaskID); cfgErr == nil {
				execCwd = cfg.Workdir
			}
		}
		handle, err = c.hostEnvs.Open(runner.WithSession(ctx, s.ID), s.BotID, runnerID)
		if err == nil {
			if cErr := taskBinding.check(ctx, c.q, s.UserID); cErr != nil {
				_ = handle.Close(context.WithoutCancel(ctx))
				return nil, snapshot, nil, cErr
			}
		}
	} else {
		if c.machines == nil {
			return nil, snapshot, nil, ErrDenied
		}
		enrollment, pErr := runner.PersonalEnrollment(ctx, c.q, c.user, runnerID)
		if pErr != nil {
			return nil, snapshot, nil, cliScopeError(pErr)
		}
		workspace, _ := c.q.AccountRunnerWorkspace(ctx, sqlc.AccountRunnerWorkspaceParams{
			UserID: s.UserID, BotID: s.BotID, RunnerID: runnerID, RunnerEnrollment: enrollment,
		})
		handle, err = c.machines.OpenPersonalWorkspace(ctx, c.user, runnerID, enrollment, workspace)
	}
	if err != nil {
		return nil, snapshot, nil, err
	}
	release := func() { _ = handle.Close(context.WithoutCancel(ctx)) }
	var vars map[string]string
	if handle.Kind() == runner.KindLocal {
		credentials, err := settings.HostOnePassword(ctx, c.q)
		if err != nil {
			release()
			return nil, snapshot, nil, err
		}
		vars = c.bots.HostCommandEnv(ctx, credentials)
	}
	if c.vault != nil && (all || len(extra) != 0) {
		if _, adminErr := accountAdminEpoch(ctx, c.q, c.user); adminErr == nil {
			snapshot, err = c.vault.LoadWorkspaceWithDex(ctx, call.BotID)
		} else {
			snapshot, err = c.vault.LoadWorkspace(ctx, call.BotID)
		}
		if err != nil {
			release()
			return nil, snapshot, nil, err
		}
	}
	if handle.Workspace() != "" {
		if vars == nil {
			vars = map[string]string{}
		}
		vars["DEX_SKILL_CACHE"] = runner.JoinTargetPath(handle.Workspace(), ".dex", "cache", "skills")
	}
	resolved, err := snapshot.CommandEnv(extra, all)
	if err != nil {
		release()
		return nil, snapshot, nil, err
	}
	if len(resolved) > 0 {
		if vars == nil {
			vars = resolved
		} else {
			maps.Copy(vars, resolved)
		}
	}
	execution, err := handle.Env(ctx, execCwd, vars)
	if err != nil {
		release()
		return nil, snapshot, nil, err
	}
	return execution, snapshot, release, nil
}

func (c *Chat) openHostExecution(ctx context.Context, call engine.TaskContext, extra map[string]string, all bool) (env.ExecutionEnv, vault.Snapshot, func(), error) {
	var snapshot vault.Snapshot
	handle, cwd, err := c.openHostTool(ctx, call)
	if err != nil {
		return nil, snapshot, nil, err
	}
	release := func() { _ = handle.Close(context.WithoutCancel(ctx)) }
	var vars map[string]string
	if handle.Kind() == runner.KindLocal {
		credentials, err := settings.HostOnePassword(ctx, c.q)
		if err != nil {
			release()
			return nil, snapshot, nil, err
		}
		vars = c.bots.HostCommandEnv(ctx, credentials)
	}
	if c.vault != nil && (all || len(extra) != 0) {
		if _, adminErr := accountAdminEpoch(ctx, c.q, c.user); adminErr == nil {
			snapshot, err = c.vault.LoadWorkspaceWithDex(ctx, call.BotID)
		} else {
			snapshot, err = c.vault.LoadWorkspace(ctx, call.BotID)
		}
		if err != nil {
			release()
			return nil, snapshot, nil, err
		}
	}
	if handle.Workspace() != "" {
		if vars == nil {
			vars = map[string]string{}
		}
		vars["DEX_SKILL_CACHE"] = runner.JoinTargetPath(handle.Workspace(), ".dex", "cache", "skills")
	}
	resolved, err := snapshot.CommandEnv(extra, all)
	if err != nil {
		release()
		return nil, snapshot, nil, err
	}
	if len(resolved) > 0 {
		if vars == nil {
			vars = resolved
		} else {
			maps.Copy(vars, resolved)
		}
	}
	execution, err := handle.Env(ctx, cwd, vars)
	if err != nil {
		release()
		return nil, snapshot, nil, err
	}
	return execution, snapshot, release, nil
}

func (c *Chat) startHostProcess(ctx context.Context, call engine.TaskContext, args session.ProcessStartArgs, start func(context.Context, engine.TaskContext, session.ProcessStartArgs) (session.MonitorInfo, error)) (session.MonitorInfo, error) {
	handle, cwd, err := c.openHostTool(ctx, call)
	if err != nil {
		return session.MonitorInfo{}, err
	}
	defer func() { _ = handle.Close(context.WithoutCancel(ctx)) }()
	var vars map[string]string
	if handle.Kind() == runner.KindLocal {
		credentials, err := settings.HostOnePassword(ctx, c.q)
		if err != nil {
			return session.MonitorInfo{}, err
		}
		vars = c.bots.HostCommandEnv(ctx, credentials)
	}
	var snapshot vault.Snapshot
	if c.vault != nil {
		if _, adminErr := accountAdminEpoch(ctx, c.q, c.user); adminErr == nil {
			snapshot, err = c.vault.LoadWorkspaceWithDex(ctx, call.BotID)
		} else {
			snapshot, err = c.vault.LoadWorkspace(ctx, call.BotID)
		}
		if err != nil {
			return session.MonitorInfo{}, err
		}
	}
	resolved, err := snapshot.CommandEnv(args.Env, args.Vault)
	if err != nil {
		return session.MonitorInfo{}, err
	}
	args.Env, args.MaskOutput = resolved, snapshot.Mask
	args.RunnerID = runner.LocalID
	if handle.Kind() != runner.KindLocal {
		var auth chatAuthorization
		if json.Unmarshal([]byte(call.AccountGrant), &auth) == nil && auth.Runner.ID != "" {
			args.RunnerID = auth.Runner.ID
		}
	}
	args.BaseEnv = vars
	args.InheritEnv = handle.Kind() != runner.KindLocal
	args.EnvKind = handle.Kind()
	args.Workspace = handle.Workspace()
	if args.Cwd == "" {
		args.Cwd = cwd
	}
	args.OutputDir = filepath.Join(c.dir, "agents", call.BotID, "background")
	if args.InheritEnv {
		args.OutputDir = runner.JoinTargetPath(args.Workspace, ".dex", "background")
	}
	return start(ctx, call, args)
}

func (c *Chat) previewRunner(ctx context.Context, call engine.TaskContext, id string) (*outbound.Client, error) {
	if _, err := accountAdminEpoch(ctx, c.q, c.user); err != nil {
		return nil, err
	}
	if _, err := accountToolUser(ctx, c.q, c.user, call); err != nil {
		return nil, err
	}
	var auth chatAuthorization
	if err := json.Unmarshal([]byte(call.AccountGrant), &auth); err != nil {
		return nil, ErrDenied
	}
	binding := auth.Runner
	if auth.CLI != nil {
		binding = auth.CLI.Runner
	}
	if id == "" || id == binding.ID {
		if binding.ID == "" {
			return nil, ErrDenied
		}
		if err := binding.check(ctx, c.q, c.user); err != nil {
			return nil, err
		}
		if binding.ID == runner.LocalID {
			return nil, nil
		}
		return c.machines.PersonalConnectionAt(ctx, c.user, binding.ID, binding.Enrollment)
	}
	enrollment, err := runner.PersonalEnrollment(ctx, c.q, c.user, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("runner does not exist")
	}
	if err != nil {
		return nil, err
	}
	return c.machines.PersonalConnectionAt(ctx, c.user, id, enrollment)
}

func (c *Chat) openHostTool(ctx context.Context, call engine.TaskContext) (runner.Handle, string, error) {
	var auth chatAuthorization
	if err := json.Unmarshal([]byte(call.AccountGrant), &auth); err != nil {
		return nil, "", ErrDenied
	}
	binding := auth.Runner
	if auth.CLI != nil {
		binding = auth.CLI.Runner
	}
	if binding.ID == "" {
		return nil, "", ErrDenied
	}
	s, err := c.q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
		RuntimeID: call.BotID, ExecutionID: sql.NullInt64{Int64: call.ConversationID, Valid: true},
	})
	if err != nil {
		return nil, "", err
	}
	if s.UserID != c.user || s.AbortPending != 0 {
		return nil, "", ErrDenied
	}
	if call.AccountOrigin == "automation" {
		grant, err := CheckAutomationRun(ctx, c.q, s, call.SourceRequestID)
		if err != nil {
			return nil, "", err
		}
		if grant != call.AccountGrant {
			return nil, "", ErrDenied
		}
		run, err := c.q.GetAutomationRun(ctx, call.SourceRequestID)
		if err != nil {
			return nil, "", err
		}
		if run.RunnerID != binding.ID {
			return nil, "", ErrDenied
		}
		cwd := run.Cwd
		var handle runner.Handle
		switch {
		case binding.ID == runner.LocalID:
			cwd, err = c.resolveLocalProject(ctx, call.BotID, cwd)
			if err == nil {
				handle, err = runner.NewLocalProvider(c.dir, "").Open(ctx, call.BotID, binding.ID)
			}
		case binding.HostRevision != "" && c.hostEnvs != nil:
			handle, err = c.hostEnvs.Open(ctx, s.BotID, binding.ID)
		default:
			return nil, "", ErrDenied
		}
		if err != nil {
			return nil, "", err
		}
		if _, err := CheckAutomationRun(ctx, c.q, s, call.SourceRequestID); err != nil {
			_ = handle.Close(context.WithoutCancel(ctx))
			return nil, "", err
		}
		return handle, cwd, nil
	}
	if binding.TaskID != "" {
		if c.hostEnvs == nil || s.ID != binding.TaskSessionID {
			return nil, "", ErrDenied
		}
		if auth.CLI != nil && auth.CLI.Cwd != "" && s.Cwd != auth.CLI.Cwd {
			return nil, "", ErrDenied
		}
		active, err := sessionRunnerGrant(ctx, c.q, s)
		if err != nil {
			return nil, "", err
		}
		if active != binding {
			return nil, "", ErrDenied
		}
		if err := authorizeChatModel(ctx, c.q, s.UserID, call.BotID, call.AccountModel, call.AccountGrant); err != nil {
			return nil, "", err
		}
		handle, err := c.hostEnvs.Open(runner.WithSession(ctx, s.ID), s.BotID, binding.ID)
		if err != nil {
			return nil, "", err
		}
		if err := binding.check(ctx, c.q, s.UserID); err != nil {
			_ = handle.Close(context.WithoutCancel(ctx))
			return nil, "", err
		}
		return handle, s.Cwd, nil
	}
	if binding.HostRevision != "" {
		if c.hostEnvs == nil || auth.CLI != nil {
			return nil, "", ErrDenied
		}
		active, err := sessionRunnerGrant(ctx, c.q, s)
		cwd := s.Cwd
		if err == nil && active.ID == "" {
			active, err = c.defaultHostRunner(ctx, c.q, s)
			if err == nil && cwd == "" {
				row, err := c.q.GetBot(ctx, s.BotID)
				if err != nil {
					return nil, "", err
				}
				cwd = row.Cwd
			}
		}
		if err != nil {
			return nil, "", err
		}
		if active != binding {
			return nil, "", ErrDenied
		}
		if err := authorizeChatModel(ctx, c.q, s.UserID, call.BotID, call.AccountModel, call.AccountGrant); err != nil {
			return nil, "", err
		}
		handle, err := c.openHostHandle(ctx, s.BotID, binding.ID)
		if err != nil {
			return nil, "", err
		}
		if err := binding.check(ctx, c.q, s.UserID); err != nil {
			_ = handle.Close(context.WithoutCancel(ctx))
			return nil, "", err
		}
		return handle, cwd, nil
	}
	active, _, cwd, err := c.cliLocation(ctx, c.q, s, call.BotID, binding.ID)
	if err != nil {
		return nil, "", err
	}
	if active != binding || auth.CLI != nil && cwd != auth.CLI.Cwd {
		return nil, "", ErrDenied
	}
	if err := authorizeChatModel(ctx, c.q, s.UserID, call.BotID, call.AccountModel, call.AccountGrant); err != nil {
		return nil, "", err
	}
	if binding.ID != runner.LocalID {
		if c.machines == nil {
			return nil, "", ErrDenied
		}
		workspace, err := c.q.AccountRunnerWorkspace(ctx, workspaceKey(s, binding))
		if err != nil {
			return nil, "", cliScopeError(err)
		}
		handle, err := c.machines.OpenPersonalWorkspace(ctx, c.user, binding.ID, binding.Enrollment, workspace)
		return handle, cwd, err
	}
	handle, err := runner.NewLocalProvider(c.dir, "").Open(ctx, call.BotID, runner.LocalID)
	return handle, cwd, err
}

func CheckHostMonitor(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, pinned session.AccountWebGrant) error {
	var auth chatAuthorization
	if json.Unmarshal([]byte(pinned.Grant), &auth) != nil {
		return ErrDenied
	}
	binding := auth.Runner
	if auth.CLI != nil {
		binding = auth.CLI.Runner
	}
	if binding.ID != runner.LocalID {
		return ErrDenied
	}
	return binding.check(ctx, q, conv.UserID)
}

func (c *Chat) RunHostMonitor(ctx context.Context, conv sqlc.Session, pinned session.AccountWebGrant, secrets *vault.Store, command string, vars map[string]string, all bool, verify func(context.Context) error) (string, bool, error) {
	runtime, err := c.q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: conv.UserID, BotID: conv.BotID})
	if err != nil {
		return "", false, err
	}
	call := engine.TaskContext{BotID: runtime, ConversationID: conv.ExecutionID.Int64, AccountGrant: pinned.Grant, AccountModel: pinned.Options.Model}
	handle, cwd, err := c.openHostTool(ctx, call)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = handle.Close(context.WithoutCancel(ctx)) }()
	if handle.Kind() != runner.KindLocal {
		return "", false, ErrDenied
	}
	snapshot, err := secrets.LoadWorkspace(ctx, runtime)
	if err != nil {
		return "", false, err
	}
	extra, err := snapshot.CommandEnv(vars, all)
	if err != nil {
		return "", false, err
	}
	credentials, err := settings.HostOnePassword(ctx, c.q)
	if err != nil {
		return "", false, err
	}
	environment := c.bots.HostCommandEnv(ctx, credentials)
	maps.Copy(environment, extra)
	execution, err := handle.Env(ctx, cwd, environment)
	if err != nil {
		return "", false, err
	}
	if err := verify(ctx); err != nil {
		return "", false, err
	}
	return engine.RunMonitorCheck(ctx, execution, command, environment, false)
}
