package runner

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner/outbound"
)

func ValidateTaskDockerConfig(in sqlc.CreateTaskDockerProvisionParams) error {
	if in.ImageID != "" && !fullDockerImageID(in.ImageID) {
		return fmt.Errorf("%w: expected a full image ID", ErrInvalidConfig)
	}
	if in.Name != "" {
		if _, err := NormalizeName(in.Name); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidConfig, err)
		}
	}
	if in.Cpus != 0 && (math.IsNaN(in.Cpus) || in.Cpus < 0.5 || in.Cpus > 64) {
		return fmt.Errorf("%w: CPUs must be between 0.5 and 64", ErrInvalidConfig)
	}
	if in.MemoryMb != 0 && (in.MemoryMb < 128 || in.MemoryMb > 1048576) {
		return fmt.Errorf("%w: memory must be between 128 and 1048576 MiB", ErrInvalidConfig)
	}
	if in.IdleStopMinutes < 0 {
		return fmt.Errorf("%w: idle stop minutes must be zero or more", ErrInvalidConfig)
	}
	if in.Workdir != "" && (!path.IsAbs(in.Workdir) || strings.ContainsRune(in.Workdir, 0)) {
		return fmt.Errorf("%w: workdir must be an absolute path", ErrInvalidConfig)
	}
	for segment := range strings.SplitSeq(in.Workdir, "/") {
		if segment == ".." {
			return fmt.Errorf("%w: workdir must not contain parent directory segments", ErrInvalidConfig)
		}
	}
	if in.RepoUrl != "" {
		repo, err := url.Parse(in.RepoUrl)
		if err != nil || repo.Scheme != "https" || repo.Hostname() == "" || repo.User != nil ||
			repo.RawQuery != "" || repo.Fragment != "" || !strings.HasPrefix(in.RepoUrl, "https://") {
			return fmt.Errorf("%w: use a credential-free HTTPS repository URL", ErrInvalidConfig)
		}
	}
	if branch := in.Branch; branch != "" {
		bad := strings.HasPrefix(branch, "-") || branch == "@" || strings.HasSuffix(branch, ".") ||
			strings.Contains(branch, "..") || strings.Contains(branch, "@{") ||
			strings.ContainsAny(branch, "~^:?*[\\") ||
			strings.IndexFunc(branch, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0
		for part := range strings.SplitSeq(branch, "/") {
			bad = bad || part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock")
		}
		if bad {
			return fmt.Errorf("%w: invalid Git branch name", ErrInvalidConfig)
		}
	}
	return nil
}

type taskPreparation struct {
	mu    sync.Mutex
	users int
}

func (d *DockerRunners) lockTaskPreparation(id string) func() {
	d.preparationMu.Lock()
	if d.preparation == nil {
		d.preparation = make(map[string]*taskPreparation)
	}
	lock := d.preparation[id]
	if lock == nil {
		lock = &taskPreparation{}
		d.preparation[id] = lock
	}
	lock.users++
	d.preparationMu.Unlock()

	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		d.preparationMu.Lock()
		lock.users--
		if lock.users == 0 {
			delete(d.preparation, id)
		}
		d.preparationMu.Unlock()
	}
}

// PrepareTaskWorkspace leaves the Task writer free during Docker and agent calls.
func (d *DockerRunners) PrepareTaskWorkspace(ctx context.Context, taskID string) error {
	id, err := d.ensureTaskContainer(ctx, taskID)
	if err != nil {
		return err
	}
	unlock := d.lockTaskPreparation(taskID)
	defer unlock()
	provision, err := d.q.GetTaskDockerProvision(ctx, taskID)
	if err != nil {
		return err
	}
	if !provision.RunnerID.Valid || provision.RunnerID.String != id {
		return ErrDockerConflict
	}
	connectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	client, err := d.runners.WaitConnection(connectCtx, id)
	cancel()
	if err != nil {
		return err
	}
	if provision.ProvisionedAt != 0 {
		return nil
	}

	opts := outbound.ExecParams{Timeout: new(30.0)}
	if err := taskWorkspaceCommand(ctx, client, opts, "mkdir", "-p", "--", provision.Workdir); err != nil {
		return err
	}
	if provision.RepoUrl != "" {
		code, err := client.Exec(ctx, []string{"test", "-e", path.Join(provision.Workdir, ".git")}, opts, nil)
		if err != nil {
			return err
		}
		switch code {
		case 0:
		case 1:
			args := []string{"git", "-c", "credential.helper=", "clone"}
			if provision.Branch != "" {
				args = append(args, "--branch", provision.Branch)
			}
			opts.Env = map[string]string{"GIT_TERMINAL_PROMPT": "0", "GIT_ALLOW_PROTOCOL": "https"}
			opts.Timeout = new(120.0)
			if err := taskWorkspaceCommand(ctx, client, opts, append(args, "--", provision.RepoUrl, provision.Workdir)...); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: check Git workspace failed", ErrDockerUnavailable)
		}
	}
	n, err := d.q.SetTaskDockerPrepared(ctx, sqlc.SetTaskDockerPreparedParams{
		TaskID: taskID, RunnerID: sql.NullString{String: id, Valid: true}, At: time.Now().UnixMilli(),
	})
	if err == nil && n != 1 {
		err = ErrDockerConflict
	}
	return err
}

func taskWorkspaceCommand(ctx context.Context, client *outbound.Client, opts outbound.ExecParams, args ...string) error {
	code, err := client.Exec(ctx, args, opts, nil)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("%w: workspace %s failed (exit %d)", ErrDockerUnavailable, args[0], code)
	}
	return nil
}

func (d *DockerRunners) ensureTaskContainer(ctx context.Context, taskID string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, err := d.q.GetTaskDockerProvision(ctx, taskID)
	if err != nil {
		return "", err
	}
	if !p.RunnerID.Valid {
		in := DockerInstanceInput{HostID: p.HostID, Name: p.Name}
		if p.ImageID != "" {
			in.ImageID = new(p.ImageID)
		}
		if p.Cpus != 0 {
			in.Cpus = new(p.Cpus)
		}
		if p.MemoryMb != 0 {
			in.MemoryMB = new(p.MemoryMb)
		}
		item, err := d.create(ctx, in, p)
		return item.RunnerID, err
	}
	id := p.RunnerID.String
	row, err := d.q.GetDockerRunner(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return id, fmt.Errorf("%w: Task workspace is missing", ErrDockerConflict)
	}
	if err != nil {
		return id, err
	}
	if row.Phase != "ready" {
		return id, fmt.Errorf("%w: Task Runner is %s", ErrDockerConflict, row.Phase)
	}
	return id, d.ensureDockerAvailableLocked(ctx, row)
}

func (d *DockerRunners) ensureDockerAvailableLocked(ctx context.Context, row sqlc.DockerRunner) error {
	if row.StopReason == "manual" {
		return fmt.Errorf("%w: use Settings → Runners → Start to resume this manually stopped Runner", ErrDockerConflict)
	}
	client, err := d.host(ctx, row.HostID)
	if err != nil {
		return err
	}
	state, err := inspectDocker(ctx, client, row)
	if err != nil {
		return err
	}
	switch {
	case state.Status == "running":
		if row.StopReason == "idle" {
			return d.q.RecordDockerStart(ctx, sqlc.RecordDockerStartParams{RunnerID: row.RunnerID, LastActivityAt: time.Now().UnixMilli()})
		}
		return nil
	case state.Status == "missing":
		return fmt.Errorf("%w: Task workspace is missing", ErrDockerConflict)
	case state.Status == "exited" && row.StopReason == "idle":
		if _, err := dockerCommand(ctx, client, nil, "start", state.ID); err != nil {
			return err
		}
		return d.q.RecordDockerStart(ctx, sqlc.RecordDockerStartParams{RunnerID: row.RunnerID, LastActivityAt: time.Now().UnixMilli()})
	default:
		return fmt.Errorf("%w: Task Runner container is %s", ErrDockerConflict, state.Status)
	}
}
