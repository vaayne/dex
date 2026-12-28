package task

import (
	"context"
	"database/sql"
	"errors"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
)

type RunnerWorkspace struct {
	Provision     sqlc.TaskDockerProvision
	Instance      runner.DockerInstance
	Collaborators []string
	Sessions      []sqlc.ListTaskRunnerSessionsRow
}

func (s *Service) RunnerWorkspace(ctx context.Context, task sqlc.Task) (RunnerWorkspace, error) {
	p, err := s.q.GetTaskDockerProvision(ctx, task.ID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && p.Mode != "create_docker" {
		return RunnerWorkspace{}, nil
	}
	if err != nil {
		return RunnerWorkspace{}, err
	}
	out := RunnerWorkspace{Provision: p}
	out.Collaborators, err = s.q.ListTaskRunnerCollaborators(ctx, task.ID)
	if err != nil {
		return out, err
	}
	out.Sessions, err = s.q.ListTaskRunnerSessions(ctx, sqlc.ListTaskRunnerSessionsParams{TaskID: task.ID, Generation: task.Generation})
	if err != nil {
		return out, err
	}
	if p.RunnerID.Valid {
		out.Instance, err = s.runners.Docker().Get(ctx, p.RunnerID.String)
		if errors.Is(err, sql.ErrNoRows) {
			out.Instance.State = "missing"
			err = nil
		}
	}
	return out, err
}

func (s *Service) RevokeRunnerSession(ctx context.Context, key string, sessionID int64) error {
	return s.revokeRunner(ctx, key, sessionID, "")
}

func (s *Service) RemoveRunnerCollaborator(ctx context.Context, key, botID string) error {
	return s.revokeRunner(ctx, key, 0, botID)
}

func (s *Service) revokeRunner(ctx context.Context, key string, sessionID int64, botID string) error {
	var changed bool
	err := s.write(ctx, func(l *Ledger, now int64) error {
		t, err := Lookup(ctx, l.q, key)
		if err != nil {
			return err
		}
		p, err := l.q.GetTaskDockerProvision(ctx, t.ID)
		if err != nil {
			return err
		}
		if p.Mode != "create_docker" {
			return ErrInvalid
		}
		revoked := sql.NullInt64{Int64: now, Valid: true}
		var ids []int64
		if botID != "" {
			if err := l.q.RemoveTaskRunnerCollaborator(ctx, sqlc.RemoveTaskRunnerCollaboratorParams{TaskID: t.ID, BotID: botID}); err != nil {
				return err
			}
			ids, err = l.q.RevokeTaskRunnerCollaboratorSessions(ctx, sqlc.RevokeTaskRunnerCollaboratorSessionsParams{
				TaskID: t.ID, Generation: t.Generation, BotID: botID, RevokedAt: revoked,
			})
		} else {
			ids, err = l.q.RevokeTaskRunnerSession(ctx, sqlc.RevokeTaskRunnerSessionParams{
				TaskID: t.ID, Generation: t.Generation, SessionID: sessionID, RevokedAt: revoked,
			})
		}
		if err != nil {
			return err
		}
		changed = botID != "" || len(ids) != 0
		// The stop records and the grant revocations commit together. The
		// wake callback cancels live work after that commit.
		return l.retireSessions(ctx, ids, now)
	})
	if err == nil && changed && s.onChange != nil {
		s.onChange()
	}
	return err
}
