package session

import (
	"cmp"
	"context"
	"fmt"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
)

var (
	ErrProjectInvalid  = runner.ErrInvalidPath
	errLocationChanged = fmt.Errorf("%w: the Runner changed. Reopen the location and try again", engine.ErrBusy)
)

type ProjectSelection struct {
	Path string // Saved override, empty to inherit.
	Cwd  string // Directory for subsequent tools in this turn.
}

// SetProject saves control state first. API changes apply on the next submit.
func (s *Service) SetProject(ctx context.Context, botID string, id int64, path string) (string, error) {
	return s.SetProjectOnRunner(ctx, botID, id, path, nil, nil)
}

// SetProjectOnRunner checks the selection and resolved machine shown in the editor.
func (s *Service) SetProjectOnRunner(ctx context.Context, botID string, id int64, path string, selectionID, machineID *string) (string, error) {
	selection, err := s.setProject(ctx, botID, id, path, nil, selectionID, machineID)
	return selection.Path, err
}

func (s *Service) setProject(ctx context.Context, botID string, id int64, path string, caller *engine.TaskContext, selectionID, machineID *string) (ProjectSelection, error) {
	release, err := s.enterNative(botID)
	if err != nil {
		return ProjectSelection{}, fmt.Errorf("%w: %w", engine.ErrBusy, err)
	}
	defer release()
	var conv sqlc.Session
	if caller == nil {
		conv, err = botSession(ctx, s.q, botID, id)
	} else {
		conv, _, err = liveToolSource(ctx, s.q, *caller)
		id = conv.ID
	}
	if err != nil {
		return ProjectSelection{}, err
	}
	if dreaming, err := InDream(ctx, s.q, conv); err != nil || dreaming {
		return ProjectSelection{}, cmp.Or(err, ErrNotFound)
	}
	target, err := projectTarget(ctx, s.q, botID, conv.RunnerID)
	if err != nil {
		return ProjectSelection{}, err
	}
	if (selectionID != nil && *selectionID != conv.RunnerID) || (machineID != nil && *machineID != target.RunnerID) {
		return ProjectSelection{}, errLocationChanged
	}
	path, err = s.engine.ResolveProjectPath(ctx, botID, conv.RunnerID, path)
	if err != nil {
		return ProjectSelection{}, err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return ProjectSelection{}, err
	}
	defer func() { _ = tx.Rollback() }()
	current, err := botSession(ctx, q, botID, id)
	if err != nil {
		return ProjectSelection{}, err
	}
	if current.RunnerID != conv.RunnerID {
		return ProjectSelection{}, errLocationChanged
	}
	cwd := path
	if caller != nil {
		current, _, err := liveToolSource(ctx, q, *caller)
		if err != nil {
			return ProjectSelection{}, err
		}
		if current.ID != id {
			return ProjectSelection{}, errSessionInvalid
		}
		if path == "" && current.RunnerID == "" {
			bot, err := q.GetBot(ctx, botID)
			if err != nil {
				return ProjectSelection{}, err
			}
			cwd = effectiveCwd(bot, current.RunnerID, path)
		}
	}
	if err := saveProject(ctx, q, botID, id, conv.RunnerID, path, target); err != nil {
		return ProjectSelection{}, err
	}
	if err := tx.Commit(); err != nil {
		return ProjectSelection{}, err
	}
	s.Changes.Publish(change.TopicSessions)
	return ProjectSelection{Path: path, Cwd: cwd}, nil
}

func (s *Service) ToolSetProject(ctx context.Context, source engine.TaskContext, path string) (ProjectSelection, error) {
	return s.setProject(ctx, source.BotID, 0, path, &source, nil, nil)
}

// RecentProjects reads activity once and filters paths that do not exist in the environment of the
// bot or in runnerID.
func (s *Service) RecentProjects(ctx context.Context, botID, runnerID string) ([]string, error) {
	paths, err := s.q.ListRecentProjects(ctx, botID)
	if err != nil {
		return nil, err
	}
	return s.engine.FilterProjectPaths(ctx, botID, runnerID, paths, 8)
}

func projectTarget(ctx context.Context, q *sqlc.Queries, botID, runnerID string) (ScheduledProject, error) {
	bot, err := q.GetBot(ctx, botID)
	if err != nil {
		return ScheduledProject{}, err
	}
	return scheduledProject(ctx, q, bot, runnerID, "")
}

func saveProject(ctx context.Context, q *sqlc.Queries, botID string, id int64, runnerID, path string, target ScheduledProject) error {
	current, err := projectTarget(ctx, q, botID, runnerID)
	if err != nil {
		return err
	}
	if current != target {
		return errLocationChanged
	}
	return q.SetSessionCwd(ctx, sqlc.SetSessionCwdParams{Cwd: path, ID: id, BotID: botID})
}
