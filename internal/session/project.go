package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
)

var (
	ErrProjectForbidden = errors.New("only writable sessions can set a project directory")
	ErrProjectInvalid   = runner.ErrInvalidPath
)

// SetProject saves control state first. API changes apply on the next submit.
func (s *Service) SetProject(ctx context.Context, botID string, id int64, path string) (string, error) {
	return s.setProject(ctx, botID, id, path, nil)
}

func (s *Service) setProject(ctx context.Context, botID string, id int64, path string, caller *engine.TaskContext) (string, error) {
	release, err := s.enterNative(botID)
	if err != nil {
		return "", fmt.Errorf("%w: %w", engine.ErrBusy, err)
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
		return "", err
	}
	if ok, err := Writable(ctx, s.q, conv); err != nil || !ok {
		return "", cmp.Or(err, ErrProjectForbidden)
	}
	path, err = s.engine.ResolveProjectPath(ctx, botID, conv.RunnerID, path)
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
	if caller != nil {
		current, _, err := liveToolSource(ctx, q, *caller)
		if err != nil {
			return "", err
		}
		if current.ID != id {
			return "", errSessionInvalid
		}
	}
	if err := q.SetSessionCwd(ctx, sqlc.SetSessionCwdParams{Cwd: path, ID: id, BotID: botID}); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	s.Changes.Publish(change.TopicSessions)
	return path, nil
}

func (s *Service) ToolSetProject(ctx context.Context, source engine.TaskContext, path string) (string, error) {
	return s.setProject(ctx, source.BotID, 0, path, &source)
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
