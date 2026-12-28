package runner

import (
	"cmp"
	"context"
	"database/sql"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner/outbound"
)

const (
	dockerLabel        = "com.vaayne.dex.runner"
	dockerAgent        = "/usr/local/bin/dex-agent"
	dockerState        = "/home/dex/.local/state/dex-agent"
	dockerRunnerPrefix = "docker-"
)

var (
	dockerID               = regexp.MustCompile(`^[a-f0-9]{64}$`)
	dockerRunnerID         = regexp.MustCompile(`^docker-[a-f0-9]{32}$`)
	errDockerPendingCreate = errors.New("no container found for the pending create; cleanup record retained")
	ErrDockerConflict      = errors.New("Docker Runner conflict")
	ErrDockerUnavailable   = errors.New("Docker Runner unavailable")
	ErrRunnerDenied        = errors.New("runner access denied")
)

// DockerRunners owns the fixed Docker operations on dedicated outbound hosts.
type DockerRunners struct {
	db            *sql.DB
	q             *sqlc.Queries
	runners       *Runners
	mu            sync.Mutex
	preparationMu sync.Mutex
	preparation   map[string]*taskPreparation
}

type DockerInstance struct {
	sqlc.DockerRunner
	Name       string
	State      string
	Online     bool
	TaskNumber int64
}

type DockerInstanceInput struct {
	HostID   string
	Name     string
	ImageID  *string
	Cpus     *float64
	MemoryMB *int64
}

type DockerHost struct {
	sqlc.ListDockerHostsRow
	Online bool
}

func (d *DockerRunners) Hosts(ctx context.Context) ([]DockerHost, []sqlc.DockerHostCandidatesRow, error) {
	hosts, err := d.q.ListDockerHosts(ctx)
	if err != nil {
		return nil, nil, err
	}
	candidates, err := d.q.DockerHostCandidates(ctx)
	if err != nil {
		return nil, nil, err
	}
	result := make([]DockerHost, len(hosts))
	for i, host := range hosts {
		result[i] = DockerHost{ListDockerHostsRow: host, Online: d.runners.online(host.RunnerID) != nil}
	}
	candidates = slices.DeleteFunc(candidates, func(row sqlc.DockerHostCandidatesRow) bool {
		return !eligibleDockerHost(row.ID, row.Kind, row.Config)
	})
	return result, candidates, nil
}

func eligibleDockerHost(id, kind, config string) bool {
	transport, err := machineConfig(config)
	return err == nil && kind == string(KindRunner) && transport != tailcatConfig && !strings.HasPrefix(id, dockerRunnerPrefix)
}

func fullDockerImageID(image string) bool {
	id, ok := strings.CutPrefix(image, "sha256:")
	return ok && dockerID.MatchString(id)
}

func (m *Manager) Docker() *DockerRunners { return m.docker }

// ReservedDockerRunnerID keeps a destroyed Runner's ID from naming a new registration.
func ReservedDockerRunnerID(id string) bool {
	return dockerRunnerID.MatchString(id)
}

func (d *DockerRunners) Configure(ctx context.Context, host, image, origin string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	u, err := url.Parse(origin)
	if !fullDockerImageID(image) || err != nil || u.Scheme != "https" ||
		u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" ||
		u.ForceQuery || u.Fragment != "" || strings.Contains(origin, "#") {
		return fmt.Errorf("%w: expected a full image ID and an HTTPS origin", ErrInvalidConfig)
	}
	row, err := d.q.GetRunner(ctx, host)
	if err != nil {
		return err
	}
	if !eligibleDockerHost(row.ID, row.Kind, row.Config) {
		return fmt.Errorf("%w: select a dedicated HTTPS Outbound Runner", ErrInvalidConfig)
	}
	n, err := d.q.ConfigureDockerHost(ctx, sqlc.ConfigureDockerHostParams{RunnerID: host, ImageID: image, Origin: origin})
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%w: reserve a new dedicated host before issuing an enrollment code", ErrDockerConflict)
	}
	return nil
}

func (d *DockerRunners) Create(ctx context.Context, in DockerInstanceInput) (DockerInstance, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.create(ctx, in, sqlc.TaskDockerProvision{})
}

func (d *DockerRunners) create(ctx context.Context, in DockerInstanceInput, task sqlc.TaskDockerProvision) (DockerInstance, error) {
	host, err := d.q.GetDockerHost(ctx, in.HostID)
	if err != nil {
		return DockerInstance{}, err
	}
	image := host.ImageID
	if in.ImageID != nil {
		image = *in.ImageID
	}
	if !fullDockerImageID(image) {
		return DockerInstance{}, fmt.Errorf("%w: expected a full image ID", ErrInvalidConfig)
	}
	marker := uuid.NewV7().String()
	id := dockerRunnerPrefix + strings.ReplaceAll(marker, "-", "")
	name, err := NormalizeName(cmp.Or(strings.TrimSpace(in.Name), id))
	if err != nil {
		return DockerInstance{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	row := sqlc.DockerRunner{
		RunnerID: id, HostID: in.HostID, Marker: marker, Phase: "creating",
		ImageID: image, CreatedAt: time.Now().UnixMilli(), IdleStopMinutes: task.IdleStopMinutes,
	}
	if in.Cpus != nil {
		row.Cpus = *in.Cpus
		if math.IsNaN(row.Cpus) || row.Cpus < 0.5 || row.Cpus > 64 {
			return DockerInstance{}, fmt.Errorf("%w: CPUs must be between 0.5 and 64", ErrInvalidConfig)
		}
	}
	if in.MemoryMB != nil {
		row.MemoryMb = *in.MemoryMB
		if row.MemoryMb < 128 || row.MemoryMb > 1048576 {
			return DockerInstance{}, fmt.Errorf("%w: memory must be between 128 and 1048576 MiB", ErrInvalidConfig)
		}
	}
	client, err := d.host(ctx, in.HostID)
	if err != nil {
		return DockerInstance{}, err
	}
	if err := checkDockerHost(ctx, client, row); err != nil {
		return DockerInstance{}, err
	}
	if err := d.reserve(ctx, row, name, task.TaskID); err != nil {
		return DockerInstance{}, err
	}
	// Once the record exists, finish or leave it for reconciliation even if the HTTP caller leaves.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
	defer cancel()
	if err := d.provision(ctx, client, host, row); err != nil {
		cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
		defer stop()
		cleanupErr := d.destroy(cleanupCtx, id, true)
		return DockerInstance{}, fmt.Errorf("Docker Runner %s: %w", id, errors.Join(err, cleanupErr))
	}
	return d.get(ctx, id)
}

func checkDockerHost(ctx context.Context, client *outbound.Client, row sqlc.DockerRunner) error {
	info, err := dockerCommand(ctx, client, nil, "info", "--format",
		`{"SecurityOptions":{{json .SecurityOptions}},"CPUCfsQuota":{{json .CPUCfsQuota}},"MemoryLimit":{{json .MemoryLimit}}}`)
	if err != nil {
		return err
	}
	var capabilities struct {
		SecurityOptions []string
		CPUCfsQuota     bool
		MemoryLimit     bool
	}
	if err := json.Unmarshal([]byte(info), &capabilities); err != nil || !slices.Contains(capabilities.SecurityOptions, "name=rootless") {
		return fmt.Errorf("%w: the management host must use rootless Docker", ErrInvalidConfig)
	}
	if row.Cpus > 0 && !capabilities.CPUCfsQuota {
		return fmt.Errorf("%w: the management host does not support CPU limits", ErrInvalidConfig)
	}
	if row.MemoryMb > 0 && !capabilities.MemoryLimit {
		return fmt.Errorf("%w: the management host does not support memory limits", ErrInvalidConfig)
	}
	image, err := dockerCommand(ctx, client, nil, "image", "inspect", "--format", "{{.Id}}", row.ImageID)
	if err != nil || image != row.ImageID {
		return fmt.Errorf("%w: image %s is unavailable on the management host", ErrDockerUnavailable, row.ImageID)
	}
	return nil
}

func (d *DockerRunners) reserve(ctx context.Context, row sqlc.DockerRunner, name, taskID string) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := d.q.WithTx(tx)
	if _, err := q.CreateRunner(ctx, sqlc.CreateRunnerParams{
		ID: row.RunnerID, Name: name, Kind: string(KindRunner), Config: "{}",
		CreatedAt: row.CreatedAt, UpdatedAt: row.CreatedAt,
	}); err != nil {
		return err
	}
	if err := q.CreateDockerRunner(ctx, sqlc.CreateDockerRunnerParams{
		RunnerID: row.RunnerID, HostID: row.HostID, Marker: row.Marker,
		ImageID: row.ImageID, Cpus: row.Cpus, MemoryMb: row.MemoryMb, CreatedAt: row.CreatedAt,
		IdleStopMinutes: row.IdleStopMinutes, LastActivityAt: row.CreatedAt,
	}); err != nil {
		return err
	}
	if taskID != "" {
		n, err := q.ReserveTaskDockerRunner(ctx, sqlc.ReserveTaskDockerRunnerParams{
			TaskID: taskID, RunnerID: sql.NullString{String: row.RunnerID, Valid: true},
		})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrDockerConflict
		}
	}
	return tx.Commit()
}

func (d *DockerRunners) provision(ctx context.Context, client *outbound.Client, host sqlc.DockerRunnerHost, row sqlc.DockerRunner) error {
	args := []string{"create", "--pull=never", "--label", dockerLabel + "=" + row.Marker,
		"--name", row.RunnerID, "--user", "10001:10001", "--cap-drop=ALL",
		"--security-opt=no-new-privileges", "--restart=unless-stopped",
		"--entrypoint", "/usr/local/bin/dex-docker-runner"}
	if row.Cpus > 0 {
		args = append(args, "--cpus", strconv.FormatFloat(row.Cpus, 'f', -1, 64))
	}
	if row.MemoryMb > 0 {
		args = append(args, "--memory", strconv.FormatInt(row.MemoryMb, 10)+"m")
	}
	id, err := dockerCommand(ctx, client, nil, append(args, row.ImageID)...)
	if err != nil {
		return err
	}
	if !dockerID.MatchString(id) {
		return fmt.Errorf("%w: Docker create returned an invalid container ID", ErrDockerConflict)
	}
	row.ContainerID = id
	state, err := inspectDocker(ctx, client, row)
	if err != nil {
		return err
	}
	if state.ID == "" {
		return fmt.Errorf("%w: container disappeared after creation", ErrDockerConflict)
	}
	if err := d.q.SetDockerContainer(ctx, sqlc.SetDockerContainerParams{RunnerID: row.RunnerID, ContainerID: id}); err != nil {
		return err
	}
	if _, err := dockerCommand(ctx, client, nil, "start", id); err != nil {
		return err
	}
	code, err := d.runners.IssueCode(ctx, row.RunnerID)
	if err != nil {
		return err
	}
	if _, err := dockerCommand(ctx, client, []byte(code+"\n"), "exec", "-i", id, dockerAgent,
		"enroll", "-state", dockerState, "-url", host.Origin, "-id", row.RunnerID); err != nil {
		return err
	}
	return d.phase(ctx, row.RunnerID, "ready")
}

func (d *DockerRunners) List(ctx context.Context) ([]DockerInstance, error) {
	rows, err := d.q.ListDockerRunners(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]DockerInstance, 0, len(rows))
	for _, row := range rows {
		result = append(result, d.view(ctx, row))
	}
	return result, nil
}

func (d *DockerRunners) Get(ctx context.Context, id string) (DockerInstance, error) {
	return d.get(ctx, id)
}

func (d *DockerRunners) get(ctx context.Context, id string) (DockerInstance, error) {
	row, err := d.q.GetDockerRunner(ctx, id)
	if err != nil {
		return DockerInstance{}, err
	}
	return d.view(ctx, row), nil
}

func (d *DockerRunners) view(ctx context.Context, row sqlc.DockerRunner) DockerInstance {
	result := DockerInstance{DockerRunner: row, Name: row.RunnerID, State: "unknown", Online: d.runners.online(row.RunnerID) != nil}
	if task, err := d.q.DockerRunnerTask(ctx, sql.NullString{String: row.RunnerID, Valid: true}); err == nil {
		result.TaskNumber = task.Number
	}
	if saved, err := d.q.GetRunner(ctx, row.RunnerID); err == nil {
		result.Name = saved.Name
	}
	if client, err := d.host(ctx, row.HostID); err == nil {
		if state, err := inspectDocker(ctx, client, row); err == nil {
			if state.ID != "" {
				result.ContainerID = state.ID
				result.ImageID = cmp.Or(result.ImageID, state.ImageID)
			}
			result.State = state.Status
		}
	}
	return result
}

// SetRunning starts or stops the same container. It keeps its identity and writable layer.
func (d *DockerRunners) SetRunning(ctx context.Context, id string, running bool) (DockerInstance, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	row, err := d.q.GetDockerRunner(ctx, id)
	if err != nil {
		return DockerInstance{}, err
	}
	if row.Phase != "ready" {
		return DockerInstance{}, fmt.Errorf("%w: destroy the incomplete Runner", ErrDockerConflict)
	}
	if !running {
		if err := d.q.SetDockerStopReason(ctx, sqlc.SetDockerStopReasonParams{RunnerID: id, StopReason: "manual"}); err != nil {
			return DockerInstance{}, err
		}
	}
	client, err := d.host(ctx, row.HostID)
	if err != nil {
		return DockerInstance{}, err
	}
	state, err := inspectDocker(ctx, client, row)
	if err != nil {
		return DockerInstance{}, err
	}
	if state.ID == "" {
		return DockerInstance{}, fmt.Errorf("%w: container is missing", ErrDockerConflict)
	}
	if running && state.Status != "running" {
		_, err = dockerCommand(ctx, client, nil, "start", state.ID)
	} else if !running && state.Status != "exited" && state.Status != "created" {
		_, err = dockerCommand(ctx, client, nil, "stop", state.ID)
	}
	if err != nil {
		return DockerInstance{}, err
	}
	if !running {
		if client := d.runners.online(id); client != nil {
			client.Close()
		}
	}
	if running {
		state, err = inspectDocker(ctx, client, row)
		if err != nil {
			return DockerInstance{}, err
		}
		if state.Status != "running" {
			return DockerInstance{}, fmt.Errorf("%w: container is not running", ErrDockerConflict)
		}
		if err := d.q.RecordDockerStart(ctx, sqlc.RecordDockerStartParams{RunnerID: id, LastActivityAt: time.Now().UnixMilli()}); err != nil {
			return DockerInstance{}, err
		}
	}
	return d.get(ctx, id)
}

func (d *DockerRunners) Destroy(ctx context.Context, id string, force bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.destroy(ctx, id, force)
}

// Start the writer before checking pending Turns. A submission either commits first
// and is counted, or waits until the instance no longer accepts new Turns.
func (d *DockerRunners) beginDestroy(ctx context.Context, id string, force bool) (sqlc.DockerRunner, error) {
	// Enrollment and connection replacement also acquire this lock before the DB.
	d.runners.mu.Lock()
	defer d.runners.mu.Unlock()
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return sqlc.DockerRunner{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := d.q.WithTx(tx)
	if err := q.SetDockerRunnerPhase(ctx, sqlc.SetDockerRunnerPhaseParams{RunnerID: id, Phase: "deleting"}); err != nil {
		return sqlc.DockerRunner{}, err
	}
	row, err := q.GetDockerRunner(ctx, id)
	if err != nil {
		return row, err
	}
	if !force {
		pending, err := q.DockerRunnerHasPendingTurns(ctx, id)
		if err != nil {
			return row, err
		}
		if pending {
			return row, activeDockerWork()
		}
	}
	client := d.runners.sessions[id].client
	if client == nil {
		return row, tx.Commit()
	}
	committed, err := client.StopAdmission(force, tx.Commit)
	if err == nil && !committed {
		err = activeDockerWork()
	}
	return row, err
}

func activeDockerWork() error {
	return fmt.Errorf("%w: the instance has active work", ErrDockerConflict)
}

func (d *DockerRunners) destroy(ctx context.Context, id string, force bool) error {
	row, err := d.beginDestroy(ctx, id, force)
	if err != nil {
		return err
	}
	if err := d.runners.Revoke(ctx, row.RunnerID); err != nil {
		return err
	}
	client, err := d.host(ctx, row.HostID)
	if err != nil {
		return err
	}
	state, err := inspectDocker(ctx, client, row)
	if err != nil {
		return err
	}
	if state.ID != "" {
		// Record a recovered full ID before removal, so another retry can establish absence.
		if row.ContainerID == "" {
			if err := d.q.SetDockerContainer(ctx, sqlc.SetDockerContainerParams{RunnerID: row.RunnerID, ContainerID: state.ID}); err != nil {
				return err
			}
		}
		if _, err := dockerCommand(ctx, client, nil, "rm", "--force", "--volumes", state.ID); err != nil {
			return err
		}
	} else if row.ContainerID == "" {
		// A Docker create RPC with no receipt can still complete on the daemon.
		// Keep the marker so a later retry can find and remove that container.
		return fmt.Errorf("%w: %w", ErrDockerConflict, errDockerPendingCreate)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := d.q.WithTx(tx)
	if err := q.ClearUnpreparedTaskDockerRunner(ctx, sql.NullString{String: id, Valid: true}); err != nil {
		return err
	}
	if err := q.RemoveDockerRunner(ctx, row.RunnerID); err != nil {
		return err
	}
	if err := q.RemoveDockerRunnerRegistration(ctx, row.RunnerID); err != nil {
		return err
	}
	return tx.Commit()
}

// Reconcile retries incomplete operations when their management host connects.
func (d *DockerRunners) Reconcile(ctx context.Context, host string) {
	if _, err := d.q.GetDockerHost(ctx, host); err != nil {
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			slog.Warn("load Docker management host", "host", host, "err", err)
		}
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	rows, err := d.q.PendingDockerRunners(ctx, host)
	if err != nil {
		slog.Warn("load pending Docker Runners", "host", host, "err", err)
		return
	}
	for _, row := range rows {
		cleanup, cancel := context.WithTimeout(ctx, 45*time.Second)
		err := d.destroy(cleanup, row.RunnerID, true)
		if errors.Is(err, errDockerPendingCreate) {
			// A late Docker create still needs its cleanup marker. An
			// unprepared Task can reserve a new marker on its next start.
			err = errors.Join(err, d.q.ClearUnpreparedTaskDockerRunner(cleanup, sql.NullString{String: row.RunnerID, Valid: true}))
		}
		cancel()
		if err != nil {
			slog.Warn("Docker Runner cleanup pending", "runner", row.RunnerID, "host", host, "err", err)
		}
	}
}

func (d *DockerRunners) phase(ctx context.Context, id, phase string) error {
	return d.q.SetDockerRunnerPhase(ctx, sqlc.SetDockerRunnerPhaseParams{RunnerID: id, Phase: phase})
}

func (d *DockerRunners) host(ctx context.Context, id string) (*outbound.Client, error) {
	client, err := d.runners.Connection(ctx, id)
	if err != nil {
		return nil, errors.Join(ErrDockerUnavailable, err)
	}
	info := client.Info()
	if info.OS != "linux" || !info.HasCapability(outbound.CapExecStdin) {
		return nil, fmt.Errorf("%w: management host needs the current Linux dex-agent", ErrInvalidConfig)
	}
	return client, nil
}

type dockerInspect struct {
	ID     string `json:"Id"`
	Image  string `json:"Image"`
	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	State struct {
		Status string `json:"Status"`
	} `json:"State"`
}

type dockerStateView struct{ ID, Status, ImageID string }

func inspectDocker(ctx context.Context, client *outbound.Client, row sqlc.DockerRunner) (dockerStateView, error) {
	out, err := dockerCommand(ctx, client, nil, "ps", "--all", "--quiet", "--no-trunc", "--filter", "label="+dockerLabel+"="+row.Marker)
	if err != nil {
		return dockerStateView{}, err
	}
	if out == "" {
		// A known ID whose label no longer matches is a conflict, not a missing container.
		if row.ContainerID != "" {
			out, err = dockerCommand(ctx, client, nil, "ps", "--all", "--quiet", "--no-trunc", "--filter", "id="+row.ContainerID)
			if err != nil {
				return dockerStateView{}, err
			}
			if out != "" {
				return dockerStateView{}, fmt.Errorf("%w: container ownership changed", ErrDockerConflict)
			}
		}
		return dockerStateView{Status: "missing"}, nil
	}
	if !dockerID.MatchString(out) || row.ContainerID != "" && out != row.ContainerID {
		return dockerStateView{}, fmt.Errorf("%w: container ownership is ambiguous", ErrDockerConflict)
	}
	data, err := dockerCommand(ctx, client, nil, "container", "inspect", "--format", `{"Id":{{json .Id}},"Image":{{json .Image}},"Config":{"Labels":{{json .Config.Labels}}},"State":{"Status":{{json .State.Status}}}}`, out)
	if err != nil {
		return dockerStateView{}, err
	}
	var checked dockerInspect
	if err := json.Unmarshal([]byte(data), &checked); err != nil || checked.ID != out || checked.Config.Labels[dockerLabel] != row.Marker {
		return dockerStateView{}, fmt.Errorf("%w: cannot confirm container ownership", ErrDockerConflict)
	}
	return dockerStateView{ID: checked.ID, Status: checked.State.Status, ImageID: checked.Image}, nil
}

func dockerCommand(ctx context.Context, client *outbound.Client, stdin []byte, args ...string) (string, error) {
	var stdout strings.Builder
	tooLarge := false
	code, err := client.Exec(ctx, append([]string{"docker"}, args...), outbound.ExecParams{
		Stdin: stdin, Timeout: new(30.0),
	}, func(text string, stream env.ShellStream) {
		if stream != env.ShellStdout {
			return
		}
		if stdout.Len()+len(text) > 8192 {
			tooLarge = true
			return
		}
		stdout.WriteString(text)
	})
	// Docker and the enrollment process can print private host details. Do not copy their output.
	if err != nil || code != 0 || tooLarge {
		return "", fmt.Errorf("%w: Docker %s failed", ErrDockerUnavailable, args[0])
	}
	return strings.TrimSpace(stdout.String()), nil
}
