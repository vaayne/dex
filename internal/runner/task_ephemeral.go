package runner

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
)

const taskRunnerReviewGrace = 10 * time.Minute

var errTaskRunnerReserved = errors.New("another caller reserved the Task Runner")

// SetTaskRunnerWake installs the Session Stop dispatcher before serving requests.
func (d *DockerRunners) SetTaskRunnerWake(wake func(int64)) { d.wakeSession = wake }

// EnsureTaskRunner returns only an online, prepared Runner for this Task generation.
func (d *DockerRunners) EnsureTaskRunner(ctx context.Context, taskID string, generation int64) (sqlc.DockerRunner, error) {
	key := sqlc.GetTaskRunnerLeaseParams{TaskID: taskID, Generation: generation}
	lease, err := d.q.GetTaskRunnerLease(ctx, key)
	if err == nil {
		return d.waitTaskRunner(ctx, lease.RunnerID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return sqlc.DockerRunner{}, err
	}
	id, err := d.createTaskRunner(ctx, key)
	if errors.Is(err, errTaskRunnerReserved) {
		lease, err = d.q.GetTaskRunnerLease(ctx, key)
		if err != nil {
			return sqlc.DockerRunner{}, errors.Join(ErrDockerUnavailable, err)
		}
		id = lease.RunnerID
	}
	if err != nil {
		return sqlc.DockerRunner{}, d.finishFailedCreate(ctx, id, err)
	}
	return d.waitTaskRunner(ctx, id)
}

func (d *DockerRunners) createTaskRunner(ctx context.Context, key sqlc.GetTaskRunnerLeaseParams) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	lease, err := d.q.GetTaskRunnerLease(ctx, key)
	if err == nil {
		return lease.RunnerID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	config, err := d.q.GetTaskEphemeralConfig(ctx, key.TaskID)
	if err != nil {
		return "", err
	}
	if config.HostID != "" {
		host, err := d.q.GetDockerHost(ctx, config.HostID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("%w: selected Docker Runner %s is not configured as Docker-only", ErrDockerUnavailable, config.HostID)
		}
		if err != nil {
			return "", err
		}
		if d.runners.online(config.HostID) == nil {
			return "", fmt.Errorf("%w: selected Docker Runner %s is offline", ErrDockerUnavailable, config.HostID)
		}
		return d.create(ctx, host, &sqlc.CreateTaskRunnerLeaseParams{TaskID: key.TaskID, Generation: key.Generation}, config.Workdir)
	}
	d.runners.mu.Lock()
	online := make([]string, 0, len(d.runners.sessions))
	for id, session := range d.runners.sessions {
		if session.client != nil {
			online = append(online, id)
		}
	}
	d.runners.mu.Unlock()
	if len(online) == 0 {
		return "", fmt.Errorf("%w: no online Docker host", ErrDockerUnavailable)
	}
	host, err := d.q.LeastLoadedDockerHost(ctx, online)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: no online Docker host", ErrDockerUnavailable)
	}
	if err != nil {
		return "", err
	}
	return d.create(ctx, host, &sqlc.CreateTaskRunnerLeaseParams{TaskID: key.TaskID, Generation: key.Generation}, config.Workdir)
}

func (d *DockerRunners) waitTaskRunner(ctx context.Context, id string) (sqlc.DockerRunner, error) {
	ctx, cancel := context.WithTimeout(ctx, dockerCreateTimeout)
	defer cancel()
	retry := time.NewTicker(100 * time.Millisecond)
	defer retry.Stop()
	for {
		row, err := d.q.GetDockerRunner(ctx, id)
		if err != nil || row.Phase == "deleting" {
			return row, errors.Join(fmt.Errorf("%w: Task Runner %s was interrupted", ErrDockerUnavailable, id), err)
		}
		if row.Phase == "ready" && d.runners.online(id) != nil {
			return row, nil
		}
		select {
		case <-ctx.Done():
			return row, errors.Join(ErrDockerUnavailable, ctx.Err())
		case <-retry.C:
		}
	}
}

// ReapTaskRunners runs one periodic lease scan. Docker Reconcile owns retries of
// incomplete container operations after a management host connects.
func (d *DockerRunners) ReapTaskRunners(ctx context.Context, now time.Time) error {
	leases, err := d.q.ListTaskRunnerLeases(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, lease := range leases {
		if err := d.reapTaskRunner(ctx, now, lease); err != nil {
			failures = append(failures, fmt.Errorf("task Runner %s: %w", lease.RunnerID, err))
		}
	}
	return errors.Join(failures...)
}

func (d *DockerRunners) reapTaskRunner(ctx context.Context, now time.Time, lease sqlc.TaskRunnerLease) error {
	task, err := d.q.GetTask(ctx, lease.TaskID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	force := task.ID == "" || task.Status == "done" || task.Status == "cancelled" || task.Generation != lease.Generation
	if !force {
		switch {
		case task.Status != "in_review" && lease.ReviewDeadline.Valid:
			return d.q.UpdateTaskRunnerReviewDeadline(ctx, sqlc.UpdateTaskRunnerReviewDeadlineParams{RunnerID: lease.RunnerID})
		case task.Status != "in_review":
			return nil
		case !lease.ReviewDeadline.Valid:
			return d.q.UpdateTaskRunnerReviewDeadline(ctx, sqlc.UpdateTaskRunnerReviewDeadlineParams{
				RunnerID: lease.RunnerID, ReviewDeadline: sql.NullInt64{Valid: true, Int64: now.Add(taskRunnerReviewGrace).UnixMilli()},
			})
		case now.UnixMilli() < lease.ReviewDeadline.Int64:
			return nil
		}
	}
	cleanup, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	err = d.destroyInstance(cleanup, lease.RunnerID, func() (sqlc.DockerRunner, error) {
		return d.beginDestroyAt(cleanup, lease.RunnerID, force, now, &lease)
	})
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errTaskRunnerLeaseChanged) || (!force && errors.Is(err, errActiveDockerWork)) {
		return nil
	}
	return err
}
