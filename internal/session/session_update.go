package session

import (
	"context"
	"fmt"
	"strconv"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
)

type UpdateArgs struct {
	Session string  `json:"session"`
	Cwd     *string `json:"cwd"`
	SettingsInput
}

type UpdateResult struct {
	Provider      string  `json:"provider"`
	ModelID       string  `json:"modelId"`
	ThinkingLevel string  `json:"thinkingLevel"`
	Session       string  `json:"session"`
	Cwd           *string `json:"cwd,omitzero"`
	Message       string  `json:"message"`

	nativeCwd *string
}

// ToolSessionUpdate saves the supplied overrides together for a writable target.
func (s *Service) ToolSessionUpdate(ctx context.Context, r engine.TaskContext, a UpdateArgs) (UpdateResult, error) {
	updateModel := a.SettingsInput != (SettingsInput{})
	if !updateModel && a.Cwd == nil {
		return UpdateResult{}, fmt.Errorf("%w: supply at least one of provider, modelId, thinkingLevel, or cwd", engine.ErrInvalidInput)
	}
	caller, err := s.sessionParent(ctx, r)
	if err != nil {
		return UpdateResult{}, err
	}
	_, source, err := liveToolSource(ctx, s.q, r)
	if err != nil {
		return UpdateResult{}, err
	}
	permission, err := s.controlTarget(ctx, s.q, caller, source, a.Session)
	if err != nil {
		return UpdateResult{}, err
	}
	target := permission.session
	unlock, err := s.lockSession(ctx, target.ID)
	if err != nil {
		return UpdateResult{}, err
	}
	defer unlock()
	release, err := s.enterNative(target.BotID)
	if err != nil {
		return UpdateResult{}, fmt.Errorf("%w: %w", engine.ErrBusy, err)
	}
	defer release()
	target, err = s.nonDreamSession(ctx, target.BotID, target.ID)
	if err != nil {
		return UpdateResult{}, err
	}
	if isolatedEventSession(target.ChannelKey) {
		return UpdateResult{}, eventScopeError()
	}
	previous := sessionSettings(target)
	config := a.Apply(previous)
	if config != previous {
		config, err = s.resolveModelSettings(ctx, config)
		if err != nil {
			return UpdateResult{}, err
		}
	}
	projectCtx := runner.WithSession(ctx, target.ID)
	var location ScheduledProject
	out := UpdateResult{Session: strconv.FormatInt(target.ID, 10), Message: "Changes apply to inputs admitted after this change."}
	if a.Cwd != nil {
		location, err = projectTarget(projectCtx, s.q, target.BotID, target.RunnerID)
		if err != nil {
			return UpdateResult{}, err
		}
		if err := checkProjectCaller(ctx, s.q, caller, location.RunnerID); err != nil {
			return UpdateResult{}, err
		}
		var path string
		switch {
		case s.engine != nil:
			path, err = s.engine.ResolveProjectPath(projectCtx, target.BotID, target.RunnerID, *a.Cwd)
		case s.accountAutomation != nil && s.accountAutomation.Project != nil:
			path, err = s.accountAutomation.Project(projectCtx, target.UserID, target.BotID, target.RunnerID, *a.Cwd)
		default:
			err = ErrNotFound
		}
		if err != nil {
			return UpdateResult{}, err
		}
		out.Cwd = new(path)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return UpdateResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	caller, source, err = liveToolSource(ctx, q, r)
	if err != nil {
		return UpdateResult{}, err
	}
	checked, err := s.controlTarget(ctx, q, caller, source, a.Session)
	if err != nil {
		return UpdateResult{}, err
	}
	if !permission.matches(checked) {
		return UpdateResult{}, ErrNotFound
	}
	current := checked.session
	if updateModel {
		if err := saveSessionSettings(ctx, q, current, config); err != nil {
			return UpdateResult{}, err
		}
		current.ModelProvider, current.ModelID, current.ThinkingLevel = config.Provider, config.ModelID, config.ThinkingLevel
	}
	bot, err := q.GetBot(ctx, current.BotID)
	if err != nil {
		return UpdateResult{}, err
	}
	if out.Cwd != nil {
		if err := checkProjectCaller(ctx, q, caller, location.RunnerID); err != nil {
			return UpdateResult{}, err
		}
		if err := saveProject(projectCtx, q, target.BotID, target.ID, target.RunnerID, *out.Cwd, location); err != nil {
			return UpdateResult{}, err
		}
		current.Cwd = *out.Cwd
	}
	effective := sessionOptions(bot, current)
	out.Provider, out.ModelID, out.ThinkingLevel = effective.Model.Provider, effective.Model.ModelID, effective.ThinkingLevel
	if out.Cwd != nil && current.ID == caller.ID {
		out.nativeCwd = new(effective.Cwd)
	}
	if err := tx.Commit(); err != nil {
		return UpdateResult{}, err
	}
	s.Changes.Publish(change.TopicSessions, change.TopicBoard, change.TopicAutomations)
	return out, nil
}

// Session control does not grant access to the target's Docker workspace.
func checkProjectCaller(ctx context.Context, q *sqlc.Queries, caller sqlc.Session, runnerID string) error {
	if runnerID == runner.LocalID {
		return nil
	}
	access, err := q.RunnerAccess(ctx, sqlc.RunnerAccessParams{TargetID: runnerID, BotID: caller.BotID})
	if err != nil {
		return err
	}
	if access.ManagedTarget || access.TaskTemporary {
		return runner.CheckRunnerAccess(runner.WithSession(ctx, caller.ID), q, caller.BotID, runnerID)
	}
	return nil
}
