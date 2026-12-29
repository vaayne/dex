package session

import (
	"context"
	"database/sql"
	"errors"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func (s *Service) checkTaskRunnerChild(ctx context.Context, q *sqlc.Queries, r engine.TaskContext, key, botID string) (sqlc.Task, error) {
	parent, source, err := liveToolSource(ctx, q, r)
	if err != nil {
		return sqlc.Task{}, err
	}
	task, config, err := s.taskRunnerChildScope(ctx, q, r, parent, source, key, botID)
	if err == nil && config.TaskID == "" {
		err = runner.ErrRunnerDenied
	}
	return task, err
}

// Only a live delivery Session or the Assignee's Main acting on the Task can
// open a child in its shared workspace.
func (s *Service) taskRunnerChildScope(ctx context.Context, q *sqlc.Queries, r engine.TaskContext, parent sqlc.Session, source sqlc.Submission, key, botID string) (sqlc.Task, sqlc.TaskEphemeralConfig, error) {
	var task sqlc.Task
	var config sqlc.TaskEphemeralConfig
	var err error
	if key == "" {
		task, _, err = tasksvc.ActiveDeliveryTask(ctx, q, parent.ID)
	} else {
		task, err = tasksvc.Lookup(ctx, q, parent.UserID, key)
	}
	if err != nil || task.ID == "" {
		return task, config, err
	}
	config, err = q.GetTaskEphemeralConfig(ctx, task.ID)
	if errors.Is(err, sql.ErrNoRows) && key == "" {
		return task, config, nil
	}
	if err != nil {
		return task, config, err
	}
	if !task.ResponsibleSessionID.Valid || (task.Status != tasksvc.StatusInProgress && task.Status != tasksvc.StatusInReview) {
		return task, config, runner.ErrRunnerDenied
	}
	if err := CheckToolWrite(ctx, q, parent, source); err != nil {
		return task, config, err
	}
	if parent.ChannelKey == MainKey {
		actor, err := tasksvc.BotForInput(ctx, q, parent, source, r.RunInputIDs...)
		if err != nil {
			return task, config, err
		}
		role, err := tasksvc.CanAct(ctx, q, actor, ToolInput(source, s.UserOrigin), task)
		if err != nil {
			return task, config, err
		}
		if role != tasksvc.RoleManager {
			return task, config, runner.ErrRunnerDenied
		}
	} else {
		lease, err := q.GetTaskRunnerLease(ctx, sqlc.GetTaskRunnerLeaseParams{TaskID: task.ID, Generation: task.Generation})
		if err != nil {
			return task, config, errors.Join(runner.ErrRunnerDenied, err)
		}
		if err := runner.CheckRunnerAccess(runner.WithSession(ctx, parent.ID), q, parent.BotID, lease.RunnerID); err != nil {
			return task, config, err
		}
	}
	if botID != task.AssigneeBotID {
		allowed, err := q.IsTaskRunnerCollaborator(ctx, sqlc.IsTaskRunnerCollaboratorParams{TaskID: task.ID, BotID: botID})
		if err != nil {
			return task, config, err
		}
		if !allowed {
			return task, config, runner.ErrRunnerDenied
		}
	}
	return task, config, nil
}
