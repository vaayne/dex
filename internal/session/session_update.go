package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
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

func (s *Service) updateTarget(ctx context.Context, q *sqlc.Queries, caller sqlc.Session, source sqlc.Submission, id string) (sqlc.Session, error) {
	if eventInputOrigin(caller, source) != "" {
		return sqlc.Session{}, eventScopeError()
	}
	if selfTarget(caller, id) {
		return caller, nil
	}
	child, err := s.childOf(ctx, q, caller, id)
	if !errors.Is(err, ErrNotFound) || caller.ChannelKey != MainKey {
		return child, err
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return sqlc.Session{}, ErrNotFound
	}
	task, active, err := tasksvc.ActiveDeliveryTask(ctx, q, n)
	if err != nil || !active || task.ResponsibleSessionID.Int64 != n {
		return sqlc.Session{}, cmp.Or(err, ErrNotFound)
	}
	actor, err := tasksvc.BotForInput(ctx, q, caller, source)
	if err != nil {
		return sqlc.Session{}, err
	}
	role, err := tasksvc.CanAct(ctx, q, actor, ToolInput(source, s.UserOrigin), task)
	if err != nil || role != tasksvc.RoleManager {
		return sqlc.Session{}, cmp.Or(err, ErrNotFound)
	}
	return botSession(ctx, q, task.AssigneeBotID, n)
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
	target, err := s.updateTarget(ctx, s.q, caller, source, a.Session)
	if err != nil {
		return UpdateResult{}, err
	}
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
	config := a.apply(sessionSettings(target))
	if updateModel {
		if err := s.validateSettings(ctx, config); err != nil {
			return UpdateResult{}, err
		}
	}
	var location ScheduledProject
	out := UpdateResult{Session: strconv.FormatInt(target.ID, 10), Message: "Changes apply to inputs admitted after this change."}
	if a.Cwd != nil {
		location, err = projectTarget(ctx, s.q, target.BotID, target.RunnerID)
		if err != nil {
			return UpdateResult{}, err
		}
		path, err := s.engine.ResolveProjectPath(ctx, target.BotID, target.RunnerID, *a.Cwd)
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
	current, err := s.updateTarget(ctx, q, caller, source, a.Session)
	if err != nil {
		return UpdateResult{}, err
	}
	if current.ID != target.ID {
		return UpdateResult{}, ErrNotFound
	}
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
		if err := saveProject(ctx, q, target.BotID, target.ID, target.RunnerID, *out.Cwd, location); err != nil {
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
