package runner

import (
	"context"
	"database/sql"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/internal/db"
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
	dockerID             = regexp.MustCompile(`^[a-f0-9]{64}$`)
	dockerRunnerID       = regexp.MustCompile(`^docker-[a-f0-9]{32}$`)
	ErrDockerConflict    = errors.New("Docker Runner conflict")
	ErrDockerUnavailable = errors.New("Docker Runner unavailable")
	ErrRunnerDenied      = errors.New("runner access denied")
)

// DockerRunners owns the fixed Docker operations on dedicated outbound hosts.
type DockerRunners struct {
	db          *sql.DB
	q           *sqlc.Queries
	runners     *Runners
	mu          sync.Mutex
	cleaning    map[string]chan struct{} // guarded by mu
	wakeSession func(int64)
}

type DockerInstance struct {
	sqlc.DockerRunner
	State  string
	Online bool
}

type DockerHost struct {
	sqlc.ListDockerHostsRow
	Online bool
}

func (d *DockerRunners) Hosts(ctx context.Context, owner string) ([]DockerHost, []sqlc.DockerHostCandidatesRow, error) {
	hosts, err := d.q.ListDockerHosts(ctx)
	if err != nil {
		return nil, nil, err
	}
	candidates, err := d.q.DockerHostCandidates(ctx)
	if err != nil {
		return nil, nil, err
	}
	result := make([]DockerHost, 0, len(hosts))
	for _, host := range hosts {
		if err := d.checkOwned(ctx, owner, host.RunnerID); errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return nil, nil, err
		}
		result = append(result, DockerHost{ListDockerHostsRow: host, Online: d.runners.online(host.RunnerID) != nil})
	}
	filtered := make([]sqlc.DockerHostCandidatesRow, 0, len(candidates))
	for _, row := range candidates {
		if !eligibleDockerHost(row.ID, row.Kind, row.Config) {
			continue
		}
		if err := d.checkOwned(ctx, owner, row.ID); errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return nil, nil, err
		}
		filtered = append(filtered, row)
	}
	return result, filtered, nil
}

func eligibleDockerHost(id, kind, config string) bool {
	transport, err := machineConfig(config)
	return err == nil && kind == string(KindRunner) && transport != tailcatConfig && !ReservedDockerRunnerID(id)
}

func (m *Manager) Docker() *DockerRunners { return m.docker }

// ReservedDockerRunnerID keeps a destroyed Runner's ID from naming a new registration.
func ReservedDockerRunnerID(id string) bool {
	return dockerRunnerID.MatchString(id)
}

func (d *DockerRunners) Configure(ctx context.Context, owner, host, image, origin string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	imageID, ok := strings.CutPrefix(image, "sha256:")
	u, err := url.Parse(origin)
	if !ok || !dockerID.MatchString(imageID) || err != nil || u.Scheme != "https" ||
		u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" ||
		u.ForceQuery || u.Fragment != "" || strings.Contains(origin, "#") {
		return fmt.Errorf("%w: expected a full image ID and an HTTPS origin", ErrInvalidConfig)
	}
	err = d.checkOwned(ctx, owner, host)
	if err != nil {
		return err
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

func (d *DockerRunners) Create(ctx context.Context, owner, hostID string) (DockerInstance, error) {
	d.mu.Lock()
	var id string
	err := d.checkOwned(ctx, owner, hostID)
	if err == nil {
		var host sqlc.DockerRunnerHost
		host, err = d.q.GetDockerHost(ctx, hostID)
		if err == nil {
			id, err = d.create(ctx, owner, host, nil, "")
		}
	}
	d.mu.Unlock()
	if err != nil {
		return DockerInstance{}, d.finishFailedCreate(ctx, owner, id, err)
	}
	return d.get(ctx, owner, id)
}

const dockerCreateTimeout = 90 * time.Second

// create runs under mu and returns the reserved ID even if provisioning failed.
func (d *DockerRunners) create(ctx context.Context, owner string, host sqlc.DockerRunnerHost, lease *sqlc.CreateTaskRunnerLeaseParams, workdir string) (string, error) {
	hostID := host.RunnerID
	client, err := d.host(ctx, owner, hostID)
	if err != nil {
		return "", err
	}
	security, err := dockerCommand(ctx, client, nil, "info", "--format", "{{json .SecurityOptions}}")
	if err != nil {
		return "", err
	}
	var options []string
	if err := json.Unmarshal([]byte(security), &options); err != nil || !slices.Contains(options, "name=rootless") {
		return "", fmt.Errorf("%w: the management host must use rootless Docker", ErrInvalidConfig)
	}
	image, err := dockerCommand(ctx, client, nil, "image", "inspect", "--format", "{{.Id}}", host.ImageID)
	if err != nil || image != host.ImageID {
		return "", fmt.Errorf("%w: configured image %s is unavailable on the management host", ErrDockerUnavailable, host.ImageID)
	}
	marker := uuid.NewV7().String()
	id := dockerRunnerPrefix + strings.ReplaceAll(marker, "-", "")
	row := sqlc.DockerRunner{RunnerID: id, HostID: hostID, Marker: marker, Phase: "creating"}
	if err := d.reserve(ctx, owner, row, lease); err != nil {
		return "", err
	}
	// Once the record exists, finish or leave it for reconciliation even if the HTTP caller leaves.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dockerCreateTimeout)
	defer cancel()
	return id, d.provision(ctx, owner, client, host, row, workdir)
}

func (d *DockerRunners) finishFailedCreate(ctx context.Context, owner, id string, err error) error {
	if id == "" {
		return err
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	cleanupErr := d.Destroy(cleanup, owner, id)
	if errors.Is(cleanupErr, sql.ErrNoRows) {
		cleanupErr = nil // Reconcile already removed the instance.
	}
	return fmt.Errorf("Docker Runner %s: %w", id, errors.Join(err, cleanupErr))
}

func (d *DockerRunners) reserve(ctx context.Context, owner string, row sqlc.DockerRunner, lease *sqlc.CreateTaskRunnerLeaseParams) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := d.q.WithTx(tx)
	now := time.Now().UnixMilli()
	if _, err := personalRunner(ctx, q, owner, row.HostID); err != nil {
		return err
	}
	if _, err := q.AccountAdminEpoch(ctx, owner); err != nil {
		return err
	}
	if _, err := q.AddAccountRunner(ctx, sqlc.AddAccountRunnerParams{
		ID: row.RunnerID, Name: row.RunnerID, OwnerID: owner, Now: now,
	}); err != nil {
		return err
	}
	if err := q.CreateDockerRunner(ctx, sqlc.CreateDockerRunnerParams{
		RunnerID: row.RunnerID, HostID: row.HostID, Marker: row.Marker,
	}); err != nil {
		return err
	}
	if lease != nil {
		task, err := q.GetTask(ctx, lease.TaskID)
		if err != nil || task.Generation != lease.Generation || (task.Status != "in_progress" && task.Status != "in_review") {
			return errors.Join(fmt.Errorf("%w: Task delivery changed", ErrDockerUnavailable), err)
		}
		params := *lease
		params.RunnerID = row.RunnerID
		n, err := q.CreateTaskRunnerLease(ctx, params)
		if err != nil {
			return err
		}
		if n == 0 {
			return errTaskRunnerReserved
		}
	}
	return tx.Commit()
}

func (d *DockerRunners) provision(ctx context.Context, owner string, client *outbound.Client, host sqlc.DockerRunnerHost, row sqlc.DockerRunner, workdir string) error {
	if err := d.checkOwned(ctx, owner, row.HostID); err != nil {
		return err
	}
	if err := d.runners.CheckPersonalSession(ctx, owner, row.HostID, client); err != nil {
		return err
	}
	id, err := dockerCommand(ctx, client, nil, "create", "--pull=never", "--label", dockerLabel+"="+row.Marker,
		"--name", row.RunnerID, "--user", "10001:10001", "--cap-drop=ALL",
		"--security-opt=no-new-privileges", "--restart=unless-stopped",
		"--entrypoint", "/usr/local/bin/dex-docker-runner", host.ImageID)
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
	code, err := d.runners.IssuePersonalCode(ctx, owner, row.RunnerID)
	if err != nil {
		return err
	}
	if _, err := dockerCommand(ctx, client, []byte(code+"\n"), "exec", "-i", id, dockerAgent,
		"enroll", "-state", dockerState, "-url", host.Origin, "-id", row.RunnerID); err != nil {
		return err
	}
	if workdir != "" {
		client, err := d.runners.WaitConnection(ctx, row.RunnerID)
		if err != nil {
			return err
		}
		code, err := client.Exec(ctx, []string{"mkdir", "-p", "--", workdir}, outbound.ExecParams{Timeout: new(30.0)}, nil)
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("%w: create Task workdir (exit %d)", ErrDockerUnavailable, code)
		}
	}
	return d.phase(ctx, row.RunnerID, "ready")
}

func (d *DockerRunners) List(ctx context.Context, owner string) ([]DockerInstance, error) {
	rows, err := d.q.ListDockerRunners(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]DockerInstance, 0, len(rows))
	for _, row := range rows {
		if err := d.ownedInstance(ctx, owner, row); errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return nil, err
		}
		result = append(result, d.view(ctx, owner, row))
	}
	return result, nil
}

func (d *DockerRunners) Get(ctx context.Context, owner, id string) (DockerInstance, error) {
	return d.get(ctx, owner, id)
}

func (d *DockerRunners) get(ctx context.Context, owner, id string) (DockerInstance, error) {
	row, err := d.q.GetDockerRunner(ctx, id)
	if err != nil {
		return DockerInstance{}, err
	}
	if err := d.ownedInstance(ctx, owner, row); err != nil {
		return DockerInstance{}, err
	}
	return d.view(ctx, owner, row), nil
}

func (d *DockerRunners) view(ctx context.Context, owner string, row sqlc.DockerRunner) DockerInstance {
	result := DockerInstance{DockerRunner: row, State: "unknown", Online: d.runners.online(row.RunnerID) != nil}
	if client, err := d.host(ctx, owner, row.HostID); err == nil {
		if state, err := inspectDocker(ctx, client, row); err == nil {
			if state.ID != "" {
				result.ContainerID = state.ID
			}
			result.State = state.Status
		}
	}
	return result
}

// SetRunning starts or stops the same container. It keeps its identity and writable layer.
func (d *DockerRunners) SetRunning(ctx context.Context, owner, id string, running bool) (DockerInstance, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	row, err := d.q.GetDockerRunner(ctx, id)
	if err != nil {
		return DockerInstance{}, err
	}
	if err := d.ownedInstance(ctx, owner, row); err != nil {
		return DockerInstance{}, err
	}
	if _, err := d.q.TaskRunnerLeaseByRunner(ctx, id); !errors.Is(err, sql.ErrNoRows) {
		if err != nil {
			return DockerInstance{}, err
		}
		return DockerInstance{}, fmt.Errorf("%w: Task Runners follow the Task lifecycle", ErrDockerConflict)
	}
	if row.Phase != "ready" {
		return DockerInstance{}, fmt.Errorf("%w: destroy the incomplete Runner", ErrDockerConflict)
	}
	client, err := d.host(ctx, owner, row.HostID)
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
	return d.get(ctx, owner, id)
}

func (d *DockerRunners) Destroy(ctx context.Context, owner, id string) error {
	return d.destroy(ctx, owner, id, true)
}

func (d *DockerRunners) destroy(ctx context.Context, owner, id string, force bool) error {
	return d.destroyInstance(ctx, owner, id, func() (sqlc.DockerRunner, error) {
		row, err := d.q.GetDockerRunner(ctx, id)
		if err != nil {
			return row, err
		}
		if err := d.ownedInstance(ctx, owner, row); err != nil {
			return row, err
		}
		return d.beginDestroy(ctx, id, force)
	})
}

// Start the writer before checking pending Turns. A submission either commits first
// and is counted, or waits until the instance no longer accepts new Turns.
func (d *DockerRunners) beginDestroy(ctx context.Context, id string, force bool) (sqlc.DockerRunner, error) {
	return d.beginDestroyAt(ctx, id, force, time.Now(), nil)
}

func (d *DockerRunners) beginDestroyAt(ctx context.Context, id string, force bool, reviewAt time.Time, expected *sqlc.TaskRunnerLease) (sqlc.DockerRunner, error) {
	// Enrollment and connection replacement also acquire this lock before the DB.
	d.runners.mu.Lock()
	defer d.runners.mu.Unlock()
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return sqlc.DockerRunner{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := d.q.WithTx(tx)
	if err := q.LockTaskWriter(ctx); err != nil {
		return sqlc.DockerRunner{}, err
	}
	row, err := q.GetDockerRunner(ctx, id)
	if err != nil {
		return row, err
	}
	lease, err := q.TaskRunnerLeaseByRunner(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return row, err
	}
	if expected != nil && lease != *expected {
		return row, errTaskRunnerLeaseChanged
	}
	client := d.runners.sessions[id].client
	commit := tx.Commit
	var sessions []int64
	if lease.RunnerID != "" {
		if !force {
			task, err := q.GetTask(ctx, lease.TaskID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return row, err
			}
			if task.Status != "in_review" || task.Generation != lease.Generation ||
				!lease.ReviewDeadline.Valid || reviewAt.UnixMilli() < lease.ReviewDeadline.Int64 {
				return row, errActiveDockerWork
			}
			activity := d.runners.dockerActivity[id]
			commit = func() error {
				if activity == nil || reviewAt.UnixMilli() < activity.Load()+taskRunnerReviewGrace.Milliseconds() {
					return errActiveDockerWork
				}
				return tx.Commit()
			}
		} else {
			sessions, err = q.TaskRunnerBoundSessions(ctx, id)
			if err != nil {
				return row, err
			}
			now := time.Now().UnixMilli()
			for _, sessionID := range sessions {
				if _, err := q.StopSessionSubmissions(ctx, sqlc.StopSessionSubmissionsParams{
					SessionID: sessionID, Now: sql.NullInt64{Int64: now, Valid: true},
				}); err != nil {
					return row, err
				}
				if err := db.RequestSessionStop(ctx, q, sessionID, now); err != nil {
					return row, err
				}
			}
		}
		if err := q.RemoveTaskRunnerLease(ctx, id); err != nil {
			return row, err
		}
	}
	if !force {
		pending, err := q.DockerRunnerHasPendingTurns(ctx, id)
		if err != nil {
			return row, err
		}
		if pending {
			return row, errActiveDockerWork
		}
		if lease.RunnerID != "" {
			active, err := q.DockerRunnerHasActiveMonitors(ctx, id)
			if err != nil {
				return row, err
			}
			if active {
				return row, errActiveDockerWork
			}
		}
	}
	if err := q.SetDockerRunnerPhase(ctx, sqlc.SetDockerRunnerPhaseParams{RunnerID: id, Phase: "deleting"}); err != nil {
		return row, err
	}
	row.Phase = "deleting"
	if client == nil {
		err = commit()
	} else {
		var committed bool
		committed, err = client.StopAdmission(force, commit)
		if err == nil && !committed {
			err = errActiveDockerWork
		}
	}
	if err == nil && d.wakeSession != nil {
		for _, id := range sessions {
			d.wakeSession(id)
		}
	}
	return row, err
}

var errActiveDockerWork = fmt.Errorf("%w: the instance has active work", ErrDockerConflict)
var errTaskRunnerLeaseChanged = errors.New("task Runner lease changed during cleanup")

// Only the lifecycle commit shares the create lock. The old instance can finish
// remote removal while its Task provisions a replacement with a different Runner ID.
func (d *DockerRunners) destroyInstance(ctx context.Context, owner, id string, begin func() (sqlc.DockerRunner, error)) error {
	for {
		d.mu.Lock()
		if pending := d.cleaning[id]; pending != nil {
			d.mu.Unlock()
			select {
			case <-pending:
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		row, err := begin()
		if err != nil {
			d.mu.Unlock()
			return err
		}
		if d.cleaning == nil {
			d.cleaning = make(map[string]chan struct{})
		}
		done := make(chan struct{})
		d.cleaning[id] = done
		d.mu.Unlock()
		defer func() {
			d.mu.Lock()
			defer d.mu.Unlock()
			delete(d.cleaning, id)
			close(done)
		}()
		return d.removeInstance(ctx, owner, row)
	}
}

func (d *DockerRunners) removeInstance(ctx context.Context, owner string, row sqlc.DockerRunner) error {
	if owner == "" {
		if reg, err := d.q.GetRunner(ctx, row.HostID); err == nil {
			owner = reg.OwnerID
		}
	}
	if err := d.runners.RemovePersonalPairing(ctx, owner, row.RunnerID, false); err != nil {
		return err
	}
	client, err := d.host(ctx, owner, row.HostID)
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
		return fmt.Errorf("%w: no container found for the pending create; cleanup record retained", ErrDockerConflict)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := d.q.WithTx(tx)
	if err := q.RemoveDockerRunner(ctx, row.RunnerID); err != nil {
		return err
	}
	if err := q.RemoveDockerRunnerRegistration(ctx, row.RunnerID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	d.runners.forgetDockerActivity(row.RunnerID)
	return nil
}

// Reconcile retries incomplete operations when their management host connects.
func (d *DockerRunners) Reconcile(ctx context.Context, host string) {
	if _, err := d.q.GetDockerHost(ctx, host); err != nil {
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			slog.Warn("load Docker management host", "host", host, "err", err)
		}
		return
	}
	registration, err := d.q.GetRunner(ctx, host)
	if err != nil {
		return
	}
	d.mu.Lock()
	rows, err := d.q.PendingDockerRunners(ctx, host)
	d.mu.Unlock()
	if err != nil {
		slog.Warn("load pending Docker Runners", "host", host, "err", err)
		return
	}
	for _, row := range rows {
		cleanup, cancel := context.WithTimeout(ctx, 45*time.Second)
		err := d.Destroy(cleanup, registration.OwnerID, row.RunnerID)
		cancel()
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("Docker Runner cleanup pending", "runner", row.RunnerID, "host", host, "err", err)
		}
	}
}

func (d *DockerRunners) phase(ctx context.Context, id, phase string) error {
	return d.q.SetDockerRunnerPhase(ctx, sqlc.SetDockerRunnerPhaseParams{RunnerID: id, Phase: phase})
}

// Check the current role and require both the host and the container Runner
// to remain unshared registrations owned by the initiating account.
func (d *DockerRunners) checkOwned(ctx context.Context, owner, id string) error {
	if _, err := d.q.AccountAdminEpoch(ctx, owner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrRunnerDenied
		}
		return err
	}
	_, err := personalRunner(ctx, d.q, owner, id)
	return err
}

func (d *DockerRunners) ownedInstance(ctx context.Context, owner string, row sqlc.DockerRunner) error {
	if err := d.checkOwned(ctx, owner, row.RunnerID); err != nil {
		return err
	}
	return d.checkOwned(ctx, owner, row.HostID)
}

func (d *DockerRunners) host(ctx context.Context, owner, id string) (*outbound.Client, error) {
	if err := d.checkOwned(ctx, owner, id); err != nil {
		return nil, err
	}
	client, err := d.runners.PersonalConnection(ctx, owner, id)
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
	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	State struct {
		Status string `json:"Status"`
	} `json:"State"`
}

type dockerStateView struct{ ID, Status string }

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
	data, err := dockerCommand(ctx, client, nil, "container", "inspect", "--format", `{"Id":{{json .Id}},"Config":{"Labels":{{json .Config.Labels}}},"State":{"Status":{{json .State.Status}}}}`, out)
	if err != nil {
		return dockerStateView{}, err
	}
	var checked dockerInspect
	if err := json.Unmarshal([]byte(data), &checked); err != nil || checked.ID != out || checked.Config.Labels[dockerLabel] != row.Marker {
		return dockerStateView{}, fmt.Errorf("%w: cannot confirm container ownership", ErrDockerConflict)
	}
	return dockerStateView{ID: checked.ID, Status: checked.State.Status}, nil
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
