package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
)

const defaultTaskRunnerWorkdir = "/home/dex/workspace"

type EphemeralRunnerConfig struct {
	HostID             string
	Workdir            string
	CollaboratorBotIDs []string
}

func (l *Ledger) configureEphemeralRunner(ctx context.Context, actor Actor, task sqlc.Task, config EphemeralRunnerConfig, now int64) error {
	if actor.kind != ActorOwner {
		return ErrForbidden
	}
	workdir := config.Workdir
	if workdir == "" {
		workdir = defaultTaskRunnerWorkdir
	}
	if !path.IsAbs(workdir) || strings.ContainsRune(workdir, 0) || strings.Contains(workdir+"/", "/../") {
		return fmt.Errorf("%w: workdir must be absolute and contain no parent segments", ErrInvalid)
	}
	if config.HostID != "" && strings.TrimSpace(config.HostID) == "" {
		return fmt.Errorf("%w: hostId cannot be blank", ErrInvalid)
	}
	hostID := strings.TrimSpace(config.HostID)
	if hostID != "" {
		if _, err := l.q.GetDockerHost(ctx, hostID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: hostId must identify a configured Docker-only Runner", ErrInvalid)
			}
			return err
		}
	}
	if err := l.q.CreateTaskEphemeralConfig(ctx, sqlc.CreateTaskEphemeralConfigParams{
		TaskID: task.ID, Workdir: workdir, HostID: hostID,
	}); err != nil {
		return err
	}
	for _, id := range config.CollaboratorBotIDs {
		if _, err := l.q.GetActiveTaskAssignee(ctx, id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: collaborator must identify an active Bot", ErrInvalid)
			}
			return err
		}
		if err := l.q.AddTaskRunnerCollaborator(ctx, sqlc.AddTaskRunnerCollaboratorParams{TaskID: task.ID, BotID: id, CreatedAt: now}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) ConfigureDocker(docker *runner.DockerRunners) { s.docker = docker }

func (s *Service) EnsureTaskRunner(ctx context.Context, task sqlc.Task) (sqlc.DockerRunner, error) {
	if s.docker == nil {
		return sqlc.DockerRunner{}, runner.ErrDockerUnavailable
	}
	return s.docker.EnsureTaskRunner(ctx, task.ID, task.Generation)
}

type RunnerWorkspace struct {
	Config        sqlc.TaskEphemeralConfig
	Lease         sqlc.TaskRunnerLease
	Instance      runner.DockerInstance
	Collaborators []string
}

func (s *Service) RunnerWorkspace(ctx context.Context, key string) (out RunnerWorkspace, err error) {
	task, err := Lookup(ctx, s.q, key)
	if err != nil {
		return out, err
	}
	out.Config, err = s.q.GetTaskEphemeralConfig(ctx, task.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Collaborators, err = s.q.ListTaskRunnerCollaborators(ctx, task.ID)
	if err != nil {
		return out, err
	}
	out.Lease, err = s.q.GetTaskRunnerLease(ctx, sqlc.GetTaskRunnerLeaseParams{TaskID: task.ID, Generation: task.Generation})
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Instance, err = s.docker.Get(ctx, out.Lease.RunnerID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && out.Instance.Phase == "deleting" {
		out.Lease, out.Instance = sqlc.TaskRunnerLease{}, runner.DockerInstance{}
		return out, nil
	}
	return out, err
}

func (s *Service) DestroyRunner(ctx context.Context, key string) error {
	task, err := Lookup(ctx, s.q, key)
	if err != nil {
		return err
	}
	lease, err := s.q.GetTaskRunnerLease(ctx, sqlc.GetTaskRunnerLeaseParams{TaskID: task.ID, Generation: task.Generation})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.docker.Destroy(ctx, lease.RunnerID)
}

func (s *Service) RemoveRunnerCollaborator(ctx context.Context, key, botID string) error {
	return s.write(ctx, func(l *Ledger, now int64) error {
		task, err := Lookup(ctx, l.q, key)
		if err != nil {
			return err
		}
		if _, err := l.q.GetTaskEphemeralConfig(ctx, task.ID); err != nil {
			return err
		}
		removed, err := l.q.RemoveTaskRunnerCollaborator(ctx, sqlc.RemoveTaskRunnerCollaboratorParams{TaskID: task.ID, BotID: botID})
		if err != nil || removed == 0 {
			return err
		}
		ids, err := l.q.RemoveTaskRunnerCollaboratorSessions(ctx, sqlc.RemoveTaskRunnerCollaboratorSessionsParams{
			TaskID: task.ID, Generation: task.Generation, BotID: botID,
		})
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := l.q.StopSessionSubmissions(ctx, sqlc.StopSessionSubmissionsParams{
				SessionID: id, Now: sql.NullInt64{Int64: now, Valid: true},
			}); err != nil {
				return err
			}
		}
		return l.retireSessions(ctx, ids, now)
	})
}
