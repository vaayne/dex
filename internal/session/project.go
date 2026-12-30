package session

import (
	"context"
	"fmt"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
)

var (
	ErrProjectInvalid  = runner.ErrInvalidPath
	errLocationChanged = fmt.Errorf("%w: the Runner changed. Reopen the location and try again", engine.ErrBusy)
)

// SetProject saves control state first. API changes apply on the next submit.
func (s *Service) SetProject(ctx context.Context, botID string, id int64, path string) (string, error) {
	return s.SetProjectOnRunner(ctx, botID, id, path, nil, nil)
}

// SetProjectOnRunner checks the selection and resolved machine shown in the editor.
func (s *Service) SetProjectOnRunner(ctx context.Context, botID string, id int64, path string, selectionID, machineID *string) (string, error) {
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
	target, err := projectTarget(ctx, s.q, conv)
	if err != nil {
		return "", err
	}
	if (selectionID != nil && *selectionID != conv.RunnerID) || (machineID != nil && *machineID != target.RunnerID) {
		return "", errLocationChanged
	}
	path, err = s.engine.ResolveProjectPath(ctx, botID, target.RunnerID, path)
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
	if err := saveProject(ctx, q, botID, id, conv.RunnerID, path, target); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	s.Changes.Publish(change.TopicSessions)
	return path, nil
}

// RecentProjects reads activity once and filters paths that do not exist in the environment of the
// bot or in runnerID.
func (s *Service) RecentProjects(ctx context.Context, botID, runnerID string) ([]string, error) {
	runnerID, err := validRunner(runner.ResolveID(ctx, s.q, runnerID))
	if err != nil {
		return nil, err
	}
	paths, err := s.q.ListRecentProjects(ctx, botID)
	if err != nil {
		return nil, err
	}
	return s.engine.FilterProjectPaths(ctx, botID, runnerID, paths, 8)
}

func projectTarget(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (ScheduledProject, error) {
	p, err := projectContext(ctx, q, c)
	if err != nil {
		return ScheduledProject{}, err
	}
	if err := inheritLocation(&c, p); err != nil {
		return ScheduledProject{}, err
	}
	_, err = q.GetBot(ctx, c.BotID)
	if err != nil {
		return ScheduledProject{}, err
	}
	return scheduledProject(ctx, q, c.RunnerID, c.Cwd)
}

func saveProject(ctx context.Context, q *sqlc.Queries, botID string, id int64, runnerID, path string, target ScheduledProject) error {
	conv, err := botSession(ctx, q, botID, id)
	if err != nil {
		return err
	}
	if conv.ProjectID.Valid {
		n, err := q.CountPendingSession(ctx, id)
		if err != nil {
			return err
		}
		if n > 0 {
			return errLocationChanged
		}
	}
	if conv.RunnerID != runnerID {
		return errLocationChanged
	}
	current, err := projectTarget(ctx, q, conv)
	if err != nil {
		return err
	}
	if current != target {
		return errLocationChanged
	}
	// An edited path belongs to the machine where it was validated.
	if path != "" && conv.ProjectID.Valid {
		runnerID = target.RunnerID
	}
	return q.SetSessionLocation(ctx, sqlc.SetSessionLocationParams{RunnerID: runnerID, Cwd: path, ID: id, BotID: botID})
}
