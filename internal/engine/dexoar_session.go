package engine

import (
	"cmp"
	"context"
	"errors"
	"sync"
	"time"

	"github.com/recally-io/dex/internal/dexoar"
	"github.com/recally-io/dex/internal/runner"
)

// ErrDexOARNoActiveSession reports that no matching warm or active dex-oar session handle exists.
var ErrDexOARNoActiveSession = errors.New("no active dex-oar session")

// ErrDexOARUnsupportedControl reports that the dex-oar runtime does not support the requested control.
var ErrDexOARUnsupportedControl = errors.New("dex-oar runtime does not support this control")

type dexOARFingerprint struct {
	runnerID         string
	runtime          string
	cwd              string
	externalID       string
	instructionsHash string
	bridgeMode       oarBridgeMode
	bridgeCommand    string
	bridgeURL        string
	bridgeToken      string
}

type dexOARHandle struct {
	handleID   string
	sessionID  string
	api        *dexoar.API
	conn       any // comparable *dexoar.Client or *outbound.Client
	fp         dexOARFingerprint
	model      string
	effort     string
	openedCaps dexoar.OpenedCapabilities
	active     bool
	lastUsed   time.Time
	idleTimer  *time.Timer
	cleanup    func()
	closeOnce  sync.Once

	eventMu sync.Mutex
	onEvent func(dexoar.SessionEvent)
}

func (h *dexOARHandle) setEventSink(fn func(dexoar.SessionEvent)) {
	h.eventMu.Lock()
	h.onEvent = fn
	h.eventMu.Unlock()
}

func (h *dexOARHandle) dispatchEvent(ev dexoar.SessionEvent) {
	h.eventMu.Lock()
	fn := h.onEvent
	h.eventMu.Unlock()
	if fn != nil {
		fn(ev)
	}
}

func (h *dexOARHandle) close(ctx context.Context) {
	if h == nil {
		return
	}
	h.closeOnce.Do(func() {
		if h.api != nil && h.handleID != "" {
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = h.api.CloseSession(clean, h.handleID)
		}
		if h.cleanup != nil {
			h.cleanup()
		}
	})
}

type dexOARPool struct {
	mu          sync.Mutex
	handles     map[Ref]*dexOARHandle
	closed      bool
	idleTimeout time.Duration
}

func newDexOARPool() *dexOARPool {
	return &dexOARPool{
		handles:     make(map[Ref]*dexOARHandle),
		idleTimeout: defaultDexOARIdleLimit,
	}
}

func (p *dexOARPool) acquireForTurn(ctx context.Context, ref Ref, conn any, fp dexOARFingerprint) (*dexOARHandle, bool) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, false
	}
	h := p.handles[ref]
	if h != nil && !h.active && h.conn == conn && h.fp == fp {
		if h.idleTimer != nil {
			h.idleTimer.Stop()
			h.idleTimer = nil
		}
		h.active = true
		p.mu.Unlock()
		return h, true
	}
	if h != nil && !h.active {
		if h.idleTimer != nil {
			h.idleTimer.Stop()
			h.idleTimer = nil
		}
		delete(p.handles, ref)
		p.mu.Unlock()
		h.close(ctx)
		return nil, false
	}
	p.mu.Unlock()
	return nil, false
}

func (p *dexOARPool) registerActive(ctx context.Context, ref Ref, h *dexOARHandle) bool {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return false
	}
	old := p.handles[ref]
	if old != nil && old != h && old.idleTimer != nil {
		old.idleTimer.Stop()
		old.idleTimer = nil
	}
	h.active = true
	p.handles[ref] = h
	p.mu.Unlock()
	if old != nil && old != h {
		old.close(ctx)
	}
	return true
}

func (p *dexOARPool) releaseIdle(ctx context.Context, ref Ref, h *dexOARHandle) {
	p.mu.Lock()
	if p.closed || p.handles[ref] != h {
		p.mu.Unlock()
		h.close(ctx)
		return
	}
	if h.idleTimer != nil {
		h.idleTimer.Stop()
	}
	h.active = false
	h.lastUsed = time.Now()
	timeout := cmp.Or(p.idleTimeout, defaultDexOARIdleLimit)
	idleCtx := context.WithoutCancel(ctx)
	h.idleTimer = time.AfterFunc(timeout, func() {
		p.evictIfIdle(idleCtx, ref, h)
	})
	p.mu.Unlock()
}

func (p *dexOARPool) evict(ref Ref, h *dexOARHandle) {
	p.mu.Lock()
	if p.handles[ref] == h {
		if h.idleTimer != nil {
			h.idleTimer.Stop()
			h.idleTimer = nil
		}
		delete(p.handles, ref)
	}
	p.mu.Unlock()
}

func (p *dexOARPool) evictIfIdle(ctx context.Context, ref Ref, target *dexOARHandle) {
	p.mu.Lock()
	if p.handles[ref] != target || target.active {
		p.mu.Unlock()
		return
	}
	delete(p.handles, ref)
	p.mu.Unlock()
	target.close(ctx)
}

func (p *dexOARPool) evictBot(ctx context.Context, botID string) {
	var stale []*dexOARHandle
	p.mu.Lock()
	for ref, h := range p.handles {
		if ref.BotID != botID || h.active {
			continue
		}
		if h.idleTimer != nil {
			h.idleTimer.Stop()
			h.idleTimer = nil
		}
		delete(p.handles, ref)
		stale = append(stale, h)
	}
	p.mu.Unlock()
	for _, h := range stale {
		h.close(ctx)
	}
}

func (p *dexOARPool) closeAll(ctx context.Context) {
	p.mu.Lock()
	p.closed = true
	all := make([]*dexOARHandle, 0, len(p.handles))
	for ref, h := range p.handles {
		if h.idleTimer != nil {
			h.idleTimer.Stop()
			h.idleTimer = nil
		}
		delete(p.handles, ref)
		all = append(all, h)
	}
	p.mu.Unlock()
	for _, h := range all {
		h.close(ctx)
	}
}

func (p *dexOARPool) bridgeToken(ref Ref, command, url string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.handles[ref]
	if h == nil || h.active {
		return ""
	}
	if h.fp.bridgeCommand == command && h.fp.bridgeURL == url && h.fp.bridgeToken != "" {
		return h.fp.bridgeToken
	}
	return ""
}

func (p *dexOARPool) lookup(ref Ref) (handle *dexOARHandle, active bool, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.handles[ref]
	if h == nil {
		return nil, false, false
	}
	return h, h.active, true
}

func (p *dexOARPool) acquireForCompact(ref Ref, conn any, runnerID, runtime, cwd, externalID string) (handle *dexOARHandle, wasActive bool, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, false, false
	}
	h := p.handles[ref]
	if h == nil || h.conn != conn {
		return nil, false, false
	}
	if h.fp.runnerID != runnerID || h.fp.runtime != runtime || h.fp.cwd != cwd || h.fp.externalID != externalID {
		return nil, false, false
	}
	if h.active {
		return h, true, true
	}
	if h.idleTimer != nil {
		h.idleTimer.Stop()
		h.idleTimer = nil
	}
	h.active = true
	return h, false, true
}

func (a *Bots) dexOARPool() *dexOARPool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.dexoarPool == nil {
		a.dexoarPool = newDexOARPool()
	}
	return a.dexoarPool
}

func (a *Bots) dexOARBridgeToken(ref Ref, command, url string) string {
	a.mu.Lock()
	pool := a.dexoarPool
	a.mu.Unlock()
	if pool == nil {
		return ""
	}
	return pool.bridgeToken(ref, command, url)
}

func (a *Bots) evictDexOARBot(ctx context.Context, botID string) {
	a.mu.Lock()
	pool := a.dexoarPool
	a.mu.Unlock()
	if pool != nil {
		pool.evictBot(ctx, botID)
	}
}

func (a *Bots) closeDexOARPool(ctx context.Context) {
	a.mu.Lock()
	pool := a.dexoarPool
	a.mu.Unlock()
	if pool != nil {
		pool.closeAll(ctx)
	}
}

// SteerDexOAR sends a mid-turn steering message to an active dex-oar session handle.
func (a *Bots) SteerDexOAR(ctx context.Context, ref Ref, text, inputID string) (dexoar.ControlOutcome, error) {
	h, active, ok := a.dexOARPool().lookup(ref)
	if !ok || !active {
		return dexoar.ControlOutcome{}, ErrDexOARNoActiveSession
	}
	if !h.openedCaps.Methods.Steer {
		return dexoar.ControlOutcome{}, ErrDexOARUnsupportedControl
	}
	return h.api.Input(ctx, dexoar.InputParams{
		HandleID: h.handleID,
		Text:     text,
		Mode:     "steer",
		InputID:  inputID,
	})
}

// WithdrawDexOAR withdraws a held queued input from an open dex-oar session handle.
func (a *Bots) WithdrawDexOAR(ctx context.Context, ref Ref, inputID string) (dexoar.ControlOutcome, error) {
	h, _, ok := a.dexOARPool().lookup(ref)
	if !ok {
		return dexoar.ControlOutcome{}, ErrDexOARNoActiveSession
	}
	if !h.openedCaps.Methods.Withdraw {
		return dexoar.ControlOutcome{}, ErrDexOARUnsupportedControl
	}
	return h.api.Withdraw(ctx, dexoar.WithdrawParams{
		HandleID: h.handleID,
		InputID:  inputID,
	})
}

// StopDexOARTask stops one background task within an open dex-oar session handle.
func (a *Bots) StopDexOARTask(ctx context.Context, ref Ref, taskID string) (dexoar.ControlOutcome, error) {
	h, _, ok := a.dexOARPool().lookup(ref)
	if !ok {
		return dexoar.ControlOutcome{}, ErrDexOARNoActiveSession
	}
	if !h.openedCaps.Methods.StopTask {
		return dexoar.ControlOutcome{}, ErrDexOARUnsupportedControl
	}
	return h.api.StopTask(ctx, dexoar.StopTaskParams{
		HandleID: h.handleID,
		TaskID:   taskID,
	})
}

// CompactDexOAR runs capability-gated manual compaction on a warm or resumed dex-oar session.
func (a *Bots) CompactDexOAR(ctx context.Context, ref Ref, b CLIBinding, providerID string) (dexoar.CompactOutcome, error) {
	caps, err := a.Catalog.oarCapabilities(ctx, b, providerID)
	if err != nil {
		return dexoar.CompactOutcome{}, err
	}
	if !caps.supportsManualCompaction() {
		return dexoar.CompactOutcome{}, ErrDexOARUnsupportedControl
	}
	runnerID := cmp.Or(b.RunnerID, runner.LocalID)
	remote := runnerID != runner.LocalID
	api, conn, err := a.Catalog.dexOARConn(ctx, b.RunnerID)
	if err != nil {
		return dexoar.CompactOutcome{}, dexOARUserError(err, remote)
	}
	timeoutMS := (2 * time.Minute).Milliseconds()

	if ref.ID != 0 {
		pool := a.dexOARPool()
		if h, wasActive, ok := pool.acquireForCompact(ref, conn, runnerID, b.Runtime, b.Cwd, b.ExternalID); ok {
			if wasActive {
				if caps.ManualCompaction.ActiveTurn == "reject" {
					return dexoar.CompactOutcome{}, ErrBusy
				}
				if !h.openedCaps.Methods.Compact {
					return dexoar.CompactOutcome{}, ErrDexOARUnsupportedControl
				}
				return api.Compact(ctx, dexoar.CompactParams{HandleID: h.handleID, TimeoutMS: timeoutMS})
			}
			keep := true
			defer func() {
				if keep {
					pool.releaseIdle(ctx, ref, h)
				} else {
					pool.evict(ref, h)
					h.close(ctx)
				}
			}()
			if !h.openedCaps.Methods.Compact {
				return dexoar.CompactOutcome{}, ErrDexOARUnsupportedControl
			}
			outcome, err := api.Compact(ctx, dexoar.CompactParams{HandleID: h.handleID, TimeoutMS: timeoutMS})
			if err != nil {
				keep = false
				if isDexOARSetupError(err) {
					return dexoar.CompactOutcome{}, dexOARUserError(err, remote)
				}
				return dexoar.CompactOutcome{}, err
			}
			return outcome, nil
		}
	}

	if b.ExternalID == "" || !caps.canResume(b.ExternalID) {
		return dexoar.CompactOutcome{}, ErrDexOARUnsupportedControl
	}
	if !remote {
		pin, err := a.pinCLI(ctx, b.Cwd)
		if err != nil {
			return dexoar.CompactOutcome{}, err
		}
		if pin.Cwd != b.Cwd || (b.HostKey != "" && pin.HostKey != b.HostKey) {
			return dexoar.CompactOutcome{}, errors.New("the original local CLI host, home, or project directory is unavailable")
		}
	}

	res, err := api.OpenSession(ctx, dexoar.OpenParams{
		RuntimeID: b.Runtime,
		Cwd:       b.Cwd,
		Resume:    b.ExternalID,
	}, nil)
	if err != nil {
		if isDexOARSetupError(err) {
			return dexoar.CompactOutcome{}, dexOARUserError(err, remote)
		}
		return dexoar.CompactOutcome{}, err
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = api.CloseSession(clean, res.HandleID)
	}()
	if !res.Capabilities.Methods.Compact {
		return dexoar.CompactOutcome{}, ErrDexOARUnsupportedControl
	}
	outcome, err := api.Compact(ctx, dexoar.CompactParams{HandleID: res.HandleID, TimeoutMS: timeoutMS})
	if err != nil && isDexOARSetupError(err) {
		return dexoar.CompactOutcome{}, dexOARUserError(err, remote)
	}
	return outcome, err
}
