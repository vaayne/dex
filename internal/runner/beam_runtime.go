package runner

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	durableenv "github.com/Pi-in-Go/PiG/durable/env"
	"github.com/vaayne/dex/internal/db/sqlc"
)

// ValidateSandboxEdit protects existing sandbox IDs and stored credentials.
func ValidateSandboxEdit(saved, proposed string) error {
	before, err := parseE2BConfig(saved)
	if err != nil {
		return err
	}
	after, err := parseE2BConfig(proposed)
	if err != nil {
		return err
	}
	if before.Backend != after.Backend {
		return fmt.Errorf("%w: sandbox backend cannot change after creation", ErrInvalidConfig)
	}
	if before.Backend == "beam" && before.Template != after.Template {
		return fmt.Errorf("%w: Beam stub cannot change after creation", ErrInvalidConfig)
	}
	return nil
}

// This prefix is excluded from Beam IDs. Only a confirmed stop can clear it.
const beamQuarantinePrefix = "!"

type beamHandle struct {
	client           *beamClient
	id               string
	home             string
	workspace        string
	ttl              int
	override         bool
	gone             atomic.Bool
	poisoned         atomic.Bool
	updateQuarantine func(context.Context, bool) error
	checkBinding     func(context.Context) error
	reopen           func(context.Context) (*beamHandle, error)
	latest           atomic.Pointer[beamHandle]

	mu     sync.RWMutex
	closed bool

	cleanupMu sync.Mutex
	stopped   bool
}

func (r *e2bRuntime) beamClient(cfg e2bConfig, spec Spec) *beamClient {
	return &beamClient{http: r.beamHTTP, token: strings.TrimSpace(spec.Secret), stub: cfg.Template}
}

func (r *e2bRuntime) stopBeam(ctx context.Context, spec Spec, id string) error {
	cfg, err := r.validate(spec)
	if err != nil {
		return err
	}
	id = strings.TrimPrefix(id, beamQuarantinePrefix)
	if !beamIdentifier.MatchString(id) {
		return errors.New("invalid Beam sandbox ID")
	}
	return r.beamClient(cfg, spec).stop(ctx, id)
}

func (h *beamHandle) create(ctx context.Context) error {
	reply, err := h.client.request(ctx, http.MethodPost, "/pods", map[string]string{"stubId": h.client.stub})
	if beamIdentifier.MatchString(reply.ID) {
		h.id = reply.ID
	}
	if err != nil {
		return err
	}
	if h.id == "" {
		return errors.New("sandbox creation in Beam did not return a valid ID")
	}
	if reply.Stub != "" && reply.Stub != h.client.stub {
		return errors.New("sandbox was created from a different Beam stub")
	}
	return h.client.connect(ctx, h.id)
}

func (h *beamHandle) prepare(ctx context.Context, workspace string) (string, error) {
	if err := h.client.ttl(ctx, h.id, h.ttl); err != nil {
		return "", err
	}
	var platform struct {
		Path string `json:"path"`
		Arch string `json:"arch"`
	}
	if err := h.client.tool(ctx, h.id, "home", map[string]any{}, &platform); err != nil {
		return "", err
	}
	if !strings.HasPrefix(platform.Path, "/") || platform.Arch == "" {
		return "", errors.New("image did not return a home directory and architecture in Beam")
	}
	h.home = platform.Path
	h.workspace = resolveE2BWorkspace(workspace, h.home)
	err := h.client.tool(ctx, h.id, "mkdir", map[string]any{"path": h.workspace, "recursive": true}, nil)
	return platform.Arch, err
}

func (r *e2bRuntime) probeBeam(ctx context.Context, cfg e2bConfig, spec Spec) (result TestResult) {
	h := &beamHandle{client: r.beamClient(cfg, spec), ttl: 60, override: true}
	defer func() {
		if h.id != "" {
			if err := h.Close(ctx); err != nil {
				result.OK = false
				result.Error = strings.TrimSpace(result.Error + " Beam probe cleanup failed. " + err.Error())
			}
		}
	}()
	if err := h.create(ctx); err != nil {
		return TestResult{Error: err.Error()}
	}
	arch, err := h.prepare(ctx, cfg.WorkspaceDir)
	if err != nil {
		return TestResult{Error: err.Error()}
	}
	var frame beamFrame
	if err := h.client.tool(ctx, h.id, "check-frame", map[string]any{}, &frame); err != nil {
		return TestResult{Error: err.Error()}
	}
	if raw, err := frame.decode(0, beamChunk); err != nil || len(raw) != beamChunk {
		return TestResult{Error: "Beam did not return a complete bounded test frame"}
	}
	return TestResult{OK: true, Platform: "linux", Arch: arch, Home: h.home}
}

func (r *e2bRuntime) openBeam(ctx context.Context, botID string, cfg e2bConfig, spec Spec, override bool) (_ *beamHandle, resultErr error) {
	h := &beamHandle{client: r.beamClient(cfg, spec), ttl: *cfg.TimeoutSeconds, override: override}
	if !override {
		h.reopen = func(next context.Context) (*beamHandle, error) {
			return r.openBeam(next, botID, cfg, spec, false)
		}
		h.updateQuarantine = func(cleanup context.Context, stopped bool) error {
			if stopped {
				return r.q.ClearBotRunnerSandboxID(cleanup, sqlc.ClearBotRunnerSandboxIDParams{
					BotID: botID, SandboxID: beamQuarantinePrefix + h.id,
				})
			}
			_, err := r.q.QuarantineBotBeamSandbox(cleanup, sqlc.QuarantineBotBeamSandboxParams{
				BotID: botID, RunnerID: spec.ID, SandboxID: h.id, QuarantinedID: beamQuarantinePrefix + h.id,
			})
			return err
		}

		h.checkBinding = func(active context.Context) error {
			row, err := r.q.GetBot(active, botID)
			if err != nil {
				return err
			}
			if row.RunnerID != spec.ID || row.RunnerSandboxID != h.id {
				if !h.poisoned.Load() {
					h.gone.Store(true)
				}
				return fmt.Errorf("%w: this Beam sandbox is no longer bound to the bot", ErrUnavailable)
			}
			return nil
		}

		unlock := r.lockBot(botID)
		defer unlock()
		row, err := r.q.GetBot(ctx, botID)
		if err != nil {
			return nil, err
		}
		if row.RunnerID != spec.ID {
			return nil, fmt.Errorf("%w: the bot no longer uses this default sandbox", ErrUnavailable)
		}
		if id := row.RunnerSandboxID; id != "" {
			if strings.HasPrefix(id, beamQuarantinePrefix) {
				if err := r.stopBeam(ctx, spec, id); err != nil {
					return nil, fmt.Errorf("reclaim quarantined Beam sandbox: %w", err)
				}
			} else {
				if !beamIdentifier.MatchString(id) {
					return nil, errors.New("invalid Beam sandbox ID")
				}
				err := h.client.connect(ctx, id)
				if err == nil {
					h.id = id
					if _, err := h.prepare(ctx, cfg.WorkspaceDir); err != nil {
						return nil, err
					}
					return h, nil
				}
				if !errors.Is(err, errBeamGone) {
					return nil, err
				}
			}
			if err := r.q.ClearBotRunnerSandboxID(ctx, sqlc.ClearBotRunnerSandboxIDParams{
				BotID: botID, SandboxID: id,
			}); err != nil {
				return nil, err
			}
		}
	}
	defer func() {
		if resultErr != nil && h.id != "" {
			resultErr = errors.Join(resultErr, h.client.stop(ctx, h.id))
		}
	}()
	if err := h.create(ctx); err != nil {
		return nil, err
	}
	if _, err := h.prepare(ctx, cfg.WorkspaceDir); err != nil {
		return nil, err
	}
	if !override {
		n, err := r.q.SetBotRunnerSandboxID(ctx, sqlc.SetBotRunnerSandboxIDParams{
			BotID: botID, RunnerID: spec.ID, SandboxID: h.id,
		})
		if err != nil {
			return nil, err
		}
		if n != 1 {
			return nil, fmt.Errorf("%w: the bot no longer uses this default sandbox", ErrUnavailable)
		}
	}
	return h, nil
}

func (*beamHandle) Kind() Kind          { return KindE2B }
func (h *beamHandle) expired() bool     { return h.override && h.gone.Load() }
func (h *beamHandle) Workspace() string { return h.workspace }
func (h *beamHandle) Home() string      { return h.home }

func (h *beamHandle) Close(ctx context.Context) error {
	if !h.override {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.gone.Load() {
		return nil
	}
	if h.poisoned.Load() {
		return h.quarantine(ctx)
	}
	if err := h.client.stop(ctx, h.id); err != nil {
		return err
	}
	h.closed = true
	return nil
}

func (h *beamHandle) Env(ctx context.Context, cwd string, extraEnv map[string]string) (durableenv.ExecutionEnv, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bound := h
	if next := h.latest.Load(); next != nil {
		bound = next
	}
	if bound.poisoned.Load() && !bound.gone.Load() {
		if err := bound.quarantine(ctx); err != nil {
			return nil, err
		}
	}
	if bound.gone.Load() {
		if h.reopen == nil {
			return nil, ErrUnavailable
		}
		next, err := h.reopen(ctx)
		if err != nil {
			return nil, err
		}
		h.latest.Store(next)
		bound = next
	}
	base := &e2bExecEnv{
		id: "e2b:" + bound.id, home: bound.home, cwd: resolveE2BTarget(bound.home, bound.workspace, cwd), shellEnv: maps.Clone(extraEnv),
	}
	return &beamExecEnv{handle: bound, e2bExecEnv: base}, nil
}

// operate keeps only the bound sandbox alive until the operation and its cleanup end.
func (h *beamHandle) operate(ctx context.Context, run func(context.Context) error) error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed || h.gone.Load() || h.poisoned.Load() {
		return ErrUnavailable
	}
	if h.checkBinding != nil {
		if err := h.checkBinding(ctx); err != nil {
			return err
		}
	}
	if err := h.client.ttl(ctx, h.id, h.ttl); err != nil {
		if errors.Is(err, errBeamGone) {
			h.gone.Store(true)
		}
		return err
	}
	active, cancel := context.WithCancel(ctx)
	defer cancel()
	heartbeat, stopHeartbeat := context.WithCancel(context.WithoutCancel(ctx))
	defer stopHeartbeat()
	renewed := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(time.Duration(h.ttl) * time.Second / 2)
		defer ticker.Stop()
		for {
			select {
			case <-heartbeat.Done():
				renewed <- nil
				return
			case <-ticker.C:
				if err := h.client.ttl(heartbeat, h.id, h.ttl); err != nil {
					if heartbeat.Err() != nil {
						renewed <- nil
					} else {
						renewed <- fmt.Errorf("renew Beam sandbox: %w", err)
						cancel()
					}
					return
				}
			}
		}
	}()
	result := run(active)
	stopHeartbeat()
	renewErr := <-renewed
	if h.poisoned.Load() {
		return errors.Join(result, renewErr)
	}
	final, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	finalErr := h.client.ttl(final, h.id, h.ttl)
	if errors.Is(renewErr, errBeamGone) || errors.Is(finalErr, errBeamGone) {
		h.gone.Store(true)
	}
	return errors.Join(result, renewErr, finalErr)
}

// quarantine prevents further work on a sandbox whose command outcome is unknown.
// A default binding records this state so a server restart cannot reconnect to it.
func (h *beamHandle) quarantine(ctx context.Context) error {
	h.poisoned.Store(true)
	h.cleanupMu.Lock()
	defer h.cleanupMu.Unlock()
	if h.gone.Load() {
		return nil
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var persistErr error
	if h.updateQuarantine != nil {
		persistErr = h.updateQuarantine(cleanup, false)
	}
	if !h.stopped {
		if err := h.client.stop(cleanup, h.id); err != nil {
			return errors.Join(persistErr, err)
		}
		h.stopped = true
	}
	if h.updateQuarantine != nil {
		persistErr = errors.Join(persistErr, h.updateQuarantine(cleanup, true))
	}
	if persistErr == nil {
		h.gone.Store(true)
	}
	return persistErr
}
