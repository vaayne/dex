package runner

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// WakeForSession checks the Session grant before starting an idle Task Runner.
// Admission and CLI reconnect use the same path.
func (d *DockerRunners) WakeForSession(ctx context.Context, botID, id string) error {
	if !ReservedDockerRunnerID(id) {
		return nil
	}
	d.mu.Lock()
	wait, err := d.wakeForSessionLocked(ctx, botID, id)
	d.mu.Unlock()
	if err != nil || !wait {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := d.runners.WaitConnection(ctx, id); err != nil {
		return err
	}
	return CheckRunnerAccess(ctx, d.q, botID, id)
}

func (d *DockerRunners) wakeForSessionLocked(ctx context.Context, botID, id string) (bool, error) {
	if err := CheckRunnerAccess(ctx, d.q, botID, id); err != nil {
		return false, err
	}
	row, err := d.q.GetDockerRunner(ctx, id)
	if err != nil {
		return false, err
	}
	_, err = d.q.DockerRunnerTask(ctx, sql.NullString{String: id, Valid: true})
	temporary := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if !temporary && row.StopReason != "manual" {
		return false, nil
	}
	if row.StopReason != "" || d.runners.online(id) == nil {
		if err := d.ensureDockerAvailableLocked(ctx, row); err != nil {
			return false, err
		}
	}
	return temporary, nil
}

// RunIdleStop stops idle containers and leaves their files and enrollment intact.
func (d *DockerRunners) RunIdleStop(ctx context.Context, interval time.Duration) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := d.stopIdleRunners(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("check idle Docker Runners", "err", err)
			}
		}
	}
}

func (d *DockerRunners) stopIdleRunners(ctx context.Context) error {
	rows, err := d.q.ListDockerRunners(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, row := range rows {
		if row.IdleStopMinutes > 0 {
			if err := d.stopIdle(ctx, row.RunnerID); err != nil {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}

func (d *DockerRunners) stopIdle(ctx context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	client := d.runners.online(id)
	if client == nil {
		return nil
	}
	row, err := d.q.GetDockerRunner(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || row.Phase != "ready" || row.StopReason == "manual" || row.IdleStopMinutes <= 0 {
		return err
	}
	activity := client.LastBusinessActivity()
	if activity > row.LastActivityAt {
		if err := d.q.RecordDockerActivity(ctx, sqlc.RecordDockerActivityParams{TargetID: id, At: activity}); err != nil {
			return err
		}
	}
	if time.Since(time.UnixMilli(max(row.LastActivityAt, activity))).Minutes() < float64(row.IdleStopMinutes) {
		return nil
	}
	host, err := d.host(ctx, row.HostID)
	if err != nil {
		return nil
	}
	state, err := inspectDocker(ctx, host, row)
	if err != nil || state.Status != "running" {
		return nil
	}
	stopped, err := client.StopAdmission(false, func() error {
		if time.Since(time.UnixMilli(client.LastBusinessActivity())).Minutes() < float64(row.IdleStopMinutes) {
			return errDockerBusy
		}
		pending, err := d.q.DockerRunnerHasPendingTurns(ctx, id)
		if err != nil {
			return err
		}
		monitors, err := d.q.DockerRunnerHasActiveMonitors(ctx, id)
		if err != nil {
			return err
		}
		if pending || monitors {
			return errDockerBusy
		}
		// Keep the wake intent even if the daemon stops the container without returning a receipt.
		intent := sqlc.SetDockerStopReasonParams{RunnerID: id, StopReason: "idle"}
		if err := d.q.SetDockerStopReason(ctx, intent); err != nil {
			return err
		}
		if _, err := dockerCommand(ctx, host, nil, "stop", state.ID); err != nil {
			current, inspectErr := inspectDocker(ctx, host, row)
			switch {
			case inspectErr == nil && current.Status == "exited":
				return nil
			case inspectErr == nil && current.Status == "running":
				intent.StopReason = ""
				return errors.Join(err, d.q.SetDockerStopReason(ctx, intent))
			default:
				return err
			}
		}
		return nil
	})
	if stopped {
		client.Close()
	}
	if errors.Is(err, errDockerBusy) {
		return nil
	}
	return err
}

var errDockerBusy = errors.New("Docker Runner is busy")
