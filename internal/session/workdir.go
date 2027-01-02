package session

import (
	"context"
	"encoding/json/v2"
	"fmt"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	tasksvc "github.com/vaayne/dex/internal/task"
)

var (
	ErrWorkdirInvalid  = runner.ErrInvalidPath
	errLocationChanged = fmt.Errorf("%w: the Runner changed. Reopen the location and try again", engine.ErrBusy)
)

// SetWorkdir saves control state first. API changes apply on the next submit.
func (s *Service) SetWorkdir(ctx context.Context, botID string, id int64, path string) (string, error) {
	return s.SetWorkdirOnRunner(ctx, botID, id, path, nil, nil)
}

// SetWorkdirOnRunner checks the selection and resolved machine shown in the editor.
func (s *Service) SetWorkdirOnRunner(ctx context.Context, botID string, id int64, path string, selectionID, machineID *string) (string, error) {
	release, err := s.enterNative(botID)
	if err != nil {
		return "", fmt.Errorf("%w: %w", engine.ErrBusy, err)
	}
	defer release()
	conv, err := s.nonDreamSession(ctx, botID, id)
	if err != nil {
		return "", err
	}
	if isolatedEventSession(conv.ChannelKey) {
		return "", eventScopeError()
	}
	target, err := editTarget(ctx, s.q, conv)
	if err != nil {
		return "", err
	}
	if (selectionID != nil && *selectionID != conv.RunnerID) || (machineID != nil && *machineID != target.RunnerID) {
		return "", errLocationChanged
	}
	path, err = s.engine.ResolveWorkdirPath(ctx, botID, target.RunnerID, path)
	if err != nil {
		return "", err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.saveWorkdir(ctx, q, botID, id, conv.RunnerID, path, target, engine.TaskContext{}); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	s.Changes.Publish(change.TopicSessions, change.TopicBoard)
	return path, nil
}

// RecentWorkdirs reads activity once and filters paths that do not exist in the environment of the
// bot or in runnerID.
func (s *Service) RecentWorkdirs(ctx context.Context, botID, runnerID string) ([]string, error) {
	runnerID, err := validRunner(runner.ResolveID(ctx, s.q, runnerID))
	if err != nil {
		return nil, err
	}
	paths, err := s.q.ListRecentWorkdirs(ctx, botID)
	if err != nil {
		return nil, err
	}
	return s.engine.FilterWorkdirPaths(ctx, botID, runnerID, paths, 8)
}

func workdirTarget(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (ScheduledWorkdir, error) {
	p, err := projectContext(ctx, q, c)
	if err != nil {
		return ScheduledWorkdir{}, err
	}
	if err := inheritLocation(&c, p); err != nil {
		return ScheduledWorkdir{}, err
	}
	_, err = q.GetBot(ctx, c.BotID)
	if err != nil {
		return ScheduledWorkdir{}, err
	}
	return scheduledWorkdir(ctx, q, c.RunnerID, c.Cwd)
}

type workdirEdit struct {
	ScheduledWorkdir
	taskID               string
	generation, revision int64
}

func editTarget(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (workdirEdit, error) {
	w, err := workdirTarget(ctx, q, c)
	if err != nil {
		return workdirEdit{}, err
	}
	target := workdirEdit{ScheduledWorkdir: w}
	t, active, err := tasksvc.ActiveDeliveryTask(ctx, q, c.ID)
	if active && t.ResponsibleSessionID.Int64 == c.ID {
		target.taskID, target.generation, target.revision = t.ID, t.Generation, t.Revision
	}
	return target, err
}

func (s *Service) saveWorkdir(ctx context.Context, q *sqlc.Queries, botID string, id int64, runnerID, path string, target workdirEdit, r engine.TaskContext) error {
	conv, err := botSession(ctx, q, botID, id)
	if err != nil {
		return err
	}
	current, err := editTarget(ctx, q, conv)
	if err != nil {
		return err
	}
	if current != target || conv.RunnerID != runnerID {
		return errLocationChanged
	}
	if target.taskID != "" {
		t, err := q.GetTask(ctx, target.taskID)
		if err != nil {
			return err
		}
		actor, source := tasksvc.Owner, db.SourceUser
		if r.ConversationID != 0 {
			caller, src, err := liveWorkSource(ctx, q, r)
			if err != nil {
				return err
			}
			actor, err = tasksvc.BotForInput(ctx, q, caller, src, r.RunInputIDs...)
			if err != nil {
				return err
			}
			source = ToolInput(src, s.UserOrigin)
		}
		_, err = tasksvc.NewLedger(q).SetWorkdir(ctx, actor, source, t, tasksvc.WorkdirChange{
			RunnerID: target.RunnerID, Path: path, ExpectedRevision: &target.revision, ExpectedGen: &target.generation, ExpectedSession: &id, ExpectedRunnerID: &target.RunnerID, ExpectedRunnerRev: &target.Revision}, s.now().UnixMilli())
		return err
	}
	if conv.ProjectID.Valid || conv.ParentID.Valid {
		var exclude []string
		if r.ConversationID != 0 {
			caller, src, err := liveWorkSource(ctx, q, r)
			if err != nil {
				return err
			}
			if caller.ID == id {
				exclude = r.RunInputIDs
				if len(exclude) == 0 {
					exclude = []string{src.ID}
				}
			}
		}
		ids, err := json.Marshal(exclude)
		if err != nil {
			return err
		}
		n, err := q.CountPendingSessionExcluding(ctx, sqlc.CountPendingSessionExcludingParams{SessionID: id, ExcludeIds: string(ids)})
		if err != nil {
			return err
		}
		if n > 0 || conv.AbortPending != 0 {
			return errLocationChanged
		}
	}
	if conv.ParentID.Valid {
		return q.SetSessionLocationExplicit(ctx, sqlc.SetSessionLocationExplicitParams{ID: id, BotID: botID, RunnerID: target.RunnerID, Cwd: path, WorkdirExplicit: 1})
	}
	if path != "" && conv.ProjectID.Valid {
		runnerID = target.RunnerID
	}
	return q.SetSessionLocation(ctx, sqlc.SetSessionLocationParams{RunnerID: runnerID, Cwd: path, ID: id, BotID: botID})
}
