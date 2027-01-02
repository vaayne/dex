package engine

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/runner/outbound"
)

type dexOARSlot struct {
	handle         *dexOARHandle
	opening        bool
	configuring    bool
	turnActive     bool
	compacting     bool
	closing        bool
	ephemeral      bool
	evictOnRelease bool
	closeErr       error
	waitCh         chan struct{}
}

// notifyLocked wakes every waiter on the old channel. retain reports whether the
// slot stays registered and needs a fresh channel. Caller holds p.mu.
func (s *dexOARSlot) notifyLocked(retain bool) {
	if s.waitCh != nil {
		close(s.waitCh)
	}
	if retain {
		s.waitCh = make(chan struct{})
	} else {
		s.waitCh = nil
	}
}

type dexOARPool struct {
	mu          sync.Mutex
	slots       map[Ref]*dexOARSlot
	closed      bool
	idleTimeout time.Duration
}

func newDexOARPool() *dexOARPool {
	return &dexOARPool{
		slots:       make(map[Ref]*dexOARSlot),
		idleTimeout: defaultDexOARIdleLimit,
	}
}

func (h *dexOARHandle) stopIdleTimer() {
	if h.idleTimer != nil {
		h.idleTimer.Stop()
		h.idleTimer = nil
	}
}

func isIgnorableDexOARCloseErr(err error) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, outbound.ErrOffline) || errors.Is(err, dexoar.ErrClosed) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "session not found")
}

func poolCloseError(err error, h *dexOARHandle, extra ...string) error {
	if err == nil {
		return nil
	}
	ids := make([]string, 0, 2+len(extra))
	if h != nil {
		ids = append(ids, h.fp.externalID, h.sessionID)
	}
	ids = append(ids, extra...)
	return redactDexOARError(err, ids...)
}

func (p *dexOARPool) notifyAndMaybeRemoveLocked(ref Ref, slot *dexOARSlot) {
	if p.slots[ref] == slot && !slot.opening && !slot.configuring && !slot.closing && !slot.turnActive && !slot.compacting && slot.handle == nil {
		delete(p.slots, ref)
		slot.notifyLocked(false)
		return
	}
	slot.notifyLocked(p.slots[ref] == slot)
}

func waitDexOARSlot(ctx context.Context, wait <-chan struct{}) error {
	select {
	case <-wait:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// acquireForTurn returns either an exclusive cold-open reservation (reused=false,
// handle=nil) or an exclusive warm handle (reused=true). The caller must finish
// with completeTurnOpen/abortTurnOpen and releaseTurn.
func (p *dexOARPool) acquireForTurn(ctx context.Context, ref Ref, conn any, fp dexOARFingerprint, independent bool) (*dexOARSlot, *dexOARHandle, bool, error) {
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return nil, nil, false, nil
		}
		slot := p.slots[ref]
		if slot == nil {
			slot = &dexOARSlot{opening: true, turnActive: true, waitCh: make(chan struct{})}
			p.slots[ref] = slot
			p.mu.Unlock()
			return slot, nil, false, nil
		}
		if slot.opening || slot.configuring || slot.closing || slot.compacting {
			wait := slot.waitCh
			p.mu.Unlock()
			if err := waitDexOARSlot(ctx, wait); err != nil {
				return nil, nil, false, err
			}
			p.mu.Lock()
			closeErr := slot.closeErr
			var err error
			if closeErr != nil && !isIgnorableDexOARCloseErr(closeErr) {
				err = poolCloseError(closeErr, nil, fp.externalID)
			}
			p.mu.Unlock()
			if err != nil {
				return nil, nil, false, err
			}
			continue
		}
		if slot.turnActive {
			p.mu.Unlock()
			return nil, nil, false, ErrBusy
		}
		if h := slot.handle; h != nil {
			h.stopIdleTimer()
			if !slot.ephemeral && h.conn == conn && h.fp == fp {
				slot.turnActive = true
				slot.configuring = true
				slot.ephemeral = false
				slot.evictOnRelease = false
				slot.closeErr = nil
				h.independent = independent
				p.mu.Unlock()
				return slot, h, true, nil
			}
			slot.handle = nil
			slot.closing = true
			p.mu.Unlock()
			err := h.close(ctx)
			p.mu.Lock()
			slot.closeErr = poolCloseError(err, h)
			slot.closing = false
			p.notifyAndMaybeRemoveLocked(ref, slot)
			p.mu.Unlock()
			if err != nil && !isIgnorableDexOARCloseErr(err) {
				return nil, nil, false, poolCloseError(err, h, fp.externalID)
			}
			if err != nil {
				slog.WarnContext(ctx, "close idle OAR session", "provider", h.fp.providerID, "err", poolCloseError(err, h))
			}
			continue
		}
		// Empty idle slot left from an interrupted lifecycle: take it over in place.
		slot.opening = true
		slot.turnActive = true
		slot.ephemeral = false
		slot.evictOnRelease = false
		slot.closeErr = nil
		p.mu.Unlock()
		return slot, nil, false, nil
	}
}

func (p *dexOARPool) finishConfigure(ref Ref, slot *dexOARSlot) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.slots[ref] == slot && slot.turnActive {
		slot.configuring = false
		slot.notifyLocked(true)
	}
}

// reopenForTurn closes a warm handle whose reconfiguration failed while keeping
// exclusive opening ownership for the caller's next OpenSession.
func (p *dexOARPool) reopenForTurn(ctx context.Context, ref Ref, slot *dexOARSlot) error {
	p.mu.Lock()
	if p.slots[ref] != slot {
		p.mu.Unlock()
		return ErrClosed
	}
	h := slot.handle
	slot.handle = nil
	slot.opening = true
	slot.turnActive = true
	slot.configuring = false
	if h == nil {
		slot.notifyLocked(true)
		p.mu.Unlock()
		return nil
	}
	slot.closing = true
	p.mu.Unlock()

	err := h.close(ctx)
	p.mu.Lock()
	slot.closeErr = poolCloseError(err, h)
	slot.closing = false
	p.notifyAndMaybeRemoveLocked(ref, slot)
	p.mu.Unlock()
	if err != nil && !isIgnorableDexOARCloseErr(err) {
		return poolCloseError(err, h)
	}
	return nil
}

func (p *dexOARPool) completeTurnOpen(ctx context.Context, ref Ref, slot *dexOARSlot, handle *dexOARHandle, independent bool) bool {
	p.mu.Lock()
	if p.closed || p.slots[ref] != slot || !slot.opening {
		p.mu.Unlock()
		_ = handle.close(context.WithoutCancel(ctx))
		return false
	}
	handle.independent = independent
	slot.handle = handle
	slot.opening = false
	slot.configuring = false
	slot.turnActive = true
	slot.ephemeral = false
	slot.closeErr = nil
	slot.notifyLocked(true)
	p.mu.Unlock()
	return true
}

func (p *dexOARPool) abortTurnOpen(ctx context.Context, ref Ref, slot *dexOARSlot) {
	p.mu.Lock()
	if p.slots[ref] != slot {
		p.mu.Unlock()
		return
	}
	h := slot.handle
	slot.handle = nil
	slot.opening = false
	slot.turnActive = false
	slot.configuring = false
	slot.compacting = false
	if h == nil {
		delete(p.slots, ref)
		slot.notifyLocked(false)
		p.mu.Unlock()
		return
	}
	slot.closing = true
	p.mu.Unlock()
	_ = h.close(context.WithoutCancel(ctx))
	p.mu.Lock()
	slot.closing = false
	p.notifyAndMaybeRemoveLocked(ref, slot)
	p.mu.Unlock()
}

// releaseTurn releases the turn's ownership. The last user closes or parks the
// handle; when a non-reject compaction still runs, that compaction finishes it.
func (p *dexOARPool) releaseTurn(ctx context.Context, ref Ref, slot *dexOARSlot, handle *dexOARHandle, keep bool) error {
	p.mu.Lock()
	if slot == nil || p.slots[ref] != slot {
		p.mu.Unlock()
		if handle != nil {
			return handle.close(ctx)
		}
		return nil
	}
	slot.turnActive = false
	slot.configuring = false
	if !keep {
		slot.evictOnRelease = true
	}
	if slot.closing {
		slot.notifyLocked(true)
		p.mu.Unlock()
		return nil
	}
	if slot.compacting {
		slot.notifyLocked(true)
		p.mu.Unlock()
		return nil
	}
	if p.closed || slot.evictOnRelease {
		h := slot.handle
		if h == nil {
			h = handle
		}
		slot.handle = nil
		slot.closing = true
		p.mu.Unlock()
		var err error
		if h != nil {
			err = h.close(ctx)
		}
		p.mu.Lock()
		slot.closeErr = poolCloseError(err, h)
		slot.closing = false
		p.notifyAndMaybeRemoveLocked(ref, slot)
		p.mu.Unlock()
		return err
	}
	h := slot.handle
	if h == nil {
		p.notifyAndMaybeRemoveLocked(ref, slot)
		p.mu.Unlock()
		return nil
	}
	h.stopIdleTimer()
	timeout := cmp.Or(p.idleTimeout, defaultDexOARIdleLimit)
	idleCtx := context.WithoutCancel(ctx)
	h.idleTimer = time.AfterFunc(timeout, func() {
		p.evictIfIdle(idleCtx, ref, slot, h)
	})
	slot.closeErr = nil
	slot.notifyLocked(true)
	p.mu.Unlock()
	return nil
}

func (p *dexOARPool) evictIfIdle(ctx context.Context, ref Ref, slot *dexOARSlot, target *dexOARHandle) {
	p.mu.Lock()
	if p.slots[ref] != slot || slot.handle != target || slot.turnActive || slot.compacting || slot.opening || slot.configuring || slot.closing {
		p.mu.Unlock()
		return
	}
	slot.handle = nil
	slot.closing = true
	target.stopIdleTimer()
	p.mu.Unlock()
	err := target.close(ctx)
	p.mu.Lock()
	slot.closeErr = poolCloseError(err, target)
	slot.closing = false
	p.notifyAndMaybeRemoveLocked(ref, slot)
	p.mu.Unlock()
}

// evictIdle marks an active/opening handle for eviction on release, or closes an
// idle one immediately behind the closing barrier.
func (p *dexOARPool) evictIdle(ctx context.Context, ref Ref) {
	p.mu.Lock()
	slot := p.slots[ref]
	if slot == nil {
		p.mu.Unlock()
		return
	}
	if slot.turnActive || slot.compacting || slot.opening || slot.configuring || slot.closing {
		slot.evictOnRelease = true
		p.mu.Unlock()
		return
	}
	h := slot.handle
	slot.handle = nil
	slot.closing = true
	if h != nil {
		h.stopIdleTimer()
	}
	p.mu.Unlock()
	var err error
	if h != nil {
		err = h.close(ctx)
	}
	p.mu.Lock()
	slot.closeErr = poolCloseError(err, h)
	slot.closing = false
	p.notifyAndMaybeRemoveLocked(ref, slot)
	p.mu.Unlock()
}

// evictIdleMatching closes only idle, unbusy handles selected by match. Active,
// opening, configuring, compacting or closing handles are never preempted.
func (p *dexOARPool) evictIdleMatching(ctx context.Context, match func(Ref, *dexOARSlot, *dexOARHandle) bool) {
	type job struct {
		ref  Ref
		slot *dexOARSlot
		h    *dexOARHandle
	}
	var jobs []job
	p.mu.Lock()
	for ref, slot := range p.slots {
		if slot.handle == nil || slot.turnActive || slot.compacting || slot.opening || slot.configuring || slot.closing {
			continue
		}
		if !match(ref, slot, slot.handle) {
			continue
		}
		h := slot.handle
		h.stopIdleTimer()
		slot.handle = nil
		slot.closing = true
		jobs = append(jobs, job{ref: ref, slot: slot, h: h})
	}
	p.mu.Unlock()

	for _, j := range jobs {
		err := j.h.close(ctx)
		p.mu.Lock()
		j.slot.closeErr = poolCloseError(err, j.h)
		j.slot.closing = false
		p.notifyAndMaybeRemoveLocked(j.ref, j.slot)
		p.mu.Unlock()
	}
}

func (p *dexOARPool) evictBot(ctx context.Context, key string) {
	p.evictIdleMatching(ctx, func(ref Ref, _ *dexOARSlot, h *dexOARHandle) bool {
		return (h.runtimeKey != "" && h.runtimeKey == key) || (h.runtimeKey == "" && ref.BotID == key)
	})
}

func (p *dexOARPool) evictConverted(ctx context.Context, key string, ids []int64) {
	set := make(map[int64]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	p.evictIdleMatching(ctx, func(ref Ref, _ *dexOARSlot, h *dexOARHandle) bool {
		return set[ref.ID] && (ref.BotID == key || h.profileBotID == key)
	})
}

func (p *dexOARPool) closeAll(ctx context.Context) {
	type job struct {
		ref  Ref
		slot *dexOARSlot
		h    *dexOARHandle
	}
	var jobs []job
	var closingWaits []<-chan struct{}
	p.mu.Lock()
	p.closed = true
	for ref, slot := range p.slots {
		if slot.closing {
			closingWaits = append(closingWaits, slot.waitCh)
			continue
		}
		if slot.handle == nil {
			slot.notifyLocked(true)
			continue
		}
		h := slot.handle
		h.stopIdleTimer()
		slot.handle = nil
		slot.closing = true
		jobs = append(jobs, job{ref: ref, slot: slot, h: h})
	}
	p.mu.Unlock()

	for _, j := range jobs {
		err := j.h.close(ctx)
		p.mu.Lock()
		j.slot.closeErr = poolCloseError(err, j.h)
		j.slot.closing = false
		j.slot.opening = false
		j.slot.configuring = false
		j.slot.turnActive = false
		j.slot.compacting = false
		if p.slots[j.ref] == j.slot {
			delete(p.slots, j.ref)
		}
		j.slot.notifyLocked(p.slots[j.ref] == j.slot)
		p.mu.Unlock()
	}
	for _, w := range closingWaits {
		<-w
	}
}

func (p *dexOARPool) bridgeToken(ctx context.Context, ref Ref, command, url string) string {
	for {
		p.mu.Lock()
		slot := p.slots[ref]
		if slot != nil && slot.compacting && !slot.ephemeral && !slot.closing {
			waitCh := slot.waitCh
			p.mu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return ""
			}
		}
		if p.closed || slot == nil || slot.opening || slot.configuring || slot.closing || slot.turnActive || slot.compacting || slot.ephemeral || slot.handle == nil || !slot.handle.mcpReady {
			p.mu.Unlock()
			return ""
		}
		h := slot.handle
		if h.fp.bridgeCommand == command && h.fp.bridgeURL == url && h.fp.bridgeToken != "" {
			token := h.fp.bridgeToken
			p.mu.Unlock()
			return token
		}
		p.mu.Unlock()
		return ""
	}
}

func (p *dexOARPool) lookup(ref Ref) (handle *dexOARHandle, active bool, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	slot := p.slots[ref]
	if slot == nil || slot.opening || slot.closing || slot.ephemeral || slot.handle == nil {
		return nil, false, false
	}
	return slot.handle, slot.turnActive, true
}

func (p *dexOARPool) steerTarget(ref Ref) (*dexOARHandle, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	slot := p.slots[ref]
	if slot == nil || slot.opening || slot.closing || slot.ephemeral || slot.handle == nil || !slot.turnActive {
		return nil, ErrDexOARNoActiveSession
	}
	h := slot.handle
	if h.independent {
		return nil, ErrOriginBusy
	}
	h.liveMu.Lock()
	defer h.liveMu.Unlock()
	if h.phase == "" {
		return nil, ErrDexOARNoActiveSession
	}
	return h, nil
}

func (p *dexOARPool) acquireForCompact(ctx context.Context, ref Ref, conn any, runnerID, runtime, cwd, externalID string, allowActiveTurn bool) (slot *dexOARSlot, handle *dexOARHandle, cold bool, err error) {
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return nil, nil, false, ErrClosed
		}
		slot := p.slots[ref]
		if slot == nil {
			slot = &dexOARSlot{opening: true, compacting: true, ephemeral: true, waitCh: make(chan struct{})}
			p.slots[ref] = slot
			p.mu.Unlock()
			return slot, nil, true, nil
		}
		if slot.closing {
			waitCh := slot.waitCh
			p.mu.Unlock()
			if err := waitDexOARSlot(ctx, waitCh); err != nil {
				return nil, nil, false, err
			}
			p.mu.Lock()
			closeErr := slot.closeErr
			var err error
			if closeErr != nil && !isIgnorableDexOARCloseErr(closeErr) {
				err = poolCloseError(closeErr, nil, externalID)
			}
			p.mu.Unlock()
			if err != nil {
				return nil, nil, false, err
			}
			continue
		}
		if slot.opening || slot.configuring || slot.compacting {
			p.mu.Unlock()
			return nil, nil, false, ErrBusy
		}
		if h := slot.handle; h != nil {
			compatible := !slot.ephemeral && h.conn == conn && h.fp.runnerID == runnerID && h.fp.runtime == runtime && h.fp.cwd == cwd && h.fp.externalID == externalID
			if compatible {
				if slot.turnActive && !allowActiveTurn {
					p.mu.Unlock()
					return nil, nil, false, ErrBusy
				}
				h.stopIdleTimer()
				slot.compacting = true
				p.mu.Unlock()
				return slot, h, false, nil
			}
			if slot.turnActive {
				p.mu.Unlock()
				return nil, nil, false, ErrBusy
			}
			h.stopIdleTimer()
			slot.handle = nil
			slot.closing = true
			p.mu.Unlock()
			closeErr := h.close(ctx)
			p.mu.Lock()
			slot.closeErr = poolCloseError(closeErr, h, externalID)
			slot.closing = false
			p.notifyAndMaybeRemoveLocked(ref, slot)
			p.mu.Unlock()
			if closeErr != nil && !isIgnorableDexOARCloseErr(closeErr) {
				return nil, nil, false, poolCloseError(closeErr, h, externalID)
			}
			continue
		}
		// Empty idle slot: occupy for cold compact.
		slot.opening = true
		slot.compacting = true
		slot.ephemeral = true
		slot.turnActive = false
		slot.evictOnRelease = false
		slot.closeErr = nil
		p.mu.Unlock()
		return slot, nil, true, nil
	}
}

func (p *dexOARPool) completeColdCompactOpen(ctx context.Context, ref Ref, slot *dexOARSlot, tempHandle *dexOARHandle) {
	p.mu.Lock()
	if p.slots[ref] == slot {
		slot.handle = tempHandle
		slot.opening = false
		slot.notifyLocked(true)
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	if tempHandle != nil {
		_ = tempHandle.close(context.WithoutCancel(ctx))
	}
}

// finishCompact releases compaction ownership. A concurrent active turn, when
// present, retains the handle and is responsible for its final release.
func (p *dexOARPool) finishCompact(ctx context.Context, ref Ref, slot *dexOARSlot, keep bool) error {
	p.mu.Lock()
	slot.compacting = false
	slot.opening = false
	if p.slots[ref] != slot {
		h := slot.handle
		p.mu.Unlock()
		if h != nil {
			return h.close(ctx)
		}
		return nil
	}
	if slot.turnActive {
		slot.notifyLocked(true)
		p.mu.Unlock()
		return nil
	}
	if p.closed || slot.evictOnRelease || slot.ephemeral || !keep || slot.handle == nil {
		h := slot.handle
		slot.handle = nil
		slot.closing = h != nil
		p.mu.Unlock()
		var err error
		if h != nil {
			err = h.close(ctx)
		}
		p.mu.Lock()
		slot.closeErr = poolCloseError(err, h)
		slot.closing = false
		p.notifyAndMaybeRemoveLocked(ref, slot)
		p.mu.Unlock()
		return err
	}
	h := slot.handle
	h.stopIdleTimer()
	timeout := cmp.Or(p.idleTimeout, defaultDexOARIdleLimit)
	idleCtx := context.WithoutCancel(ctx)
	h.idleTimer = time.AfterFunc(timeout, func() {
		p.evictIfIdle(idleCtx, ref, slot, h)
	})
	slot.closeErr = nil
	slot.notifyLocked(true)
	p.mu.Unlock()
	return nil
}

// Test and lifecycle helpers operating on already-open handles.
func (p *dexOARPool) registerActive(ctx context.Context, ref Ref, h *dexOARHandle) bool {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return false
	}
	slot := p.slots[ref]
	if slot == nil {
		slot = &dexOARSlot{waitCh: make(chan struct{})}
		p.slots[ref] = slot
	}
	old := slot.handle
	slot.handle = h
	slot.opening = false
	slot.configuring = false
	slot.turnActive = true
	slot.closing = false
	slot.ephemeral = false
	slot.evictOnRelease = false
	slot.closeErr = nil
	slot.notifyLocked(true)
	p.mu.Unlock()
	if old != nil && old != h {
		_ = old.close(ctx)
	}
	return true
}

func (p *dexOARPool) releaseIdle(ctx context.Context, ref Ref, h *dexOARHandle) {
	p.mu.Lock()
	slot := p.slots[ref]
	p.mu.Unlock()
	if slot == nil || slot.handle != h {
		return
	}
	_ = p.releaseTurn(ctx, ref, slot, h, true)
}

func (a *Bots) dexOARPool() *dexOARPool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.dexoarPool == nil {
		a.dexoarPool = newDexOARPool()
	}
	return a.dexoarPool
}

func (a *Bots) existingDexOARPool() *dexOARPool {
	a.mu.Lock()
	pool := a.dexoarPool
	a.mu.Unlock()
	return pool
}

func (a *Bots) dexOARPoolIdentity(ctx context.Context, ref Ref) (ownerRef Ref, runtimeKey, profileBotID string, err error) {
	if ref.ID == 0 {
		return ref, "", "", nil
	}
	owner, err := a.owner(ctx, durable.ConversationID(ref.ID))
	if err != nil {
		return Ref{}, "", "", err
	}
	ownerRef = Ref{BotID: owner, ID: ref.ID}
	runtimeKey, err = a.executionKey(ctx, ownerRef)
	if err != nil {
		return Ref{}, "", "", err
	}
	profileBotID = owner
	if a.config.RuntimeStorage != nil {
		profileBotID, err = a.config.RuntimeStorage(ctx, runtimeKey)
		if err != nil {
			return Ref{}, "", "", err
		}
	}
	return ownerRef, runtimeKey, profileBotID, nil
}

func (a *Bots) dexOARBridgeToken(ctx context.Context, ref Ref, command, url string) string {
	if pool := a.existingDexOARPool(); pool != nil {
		return pool.bridgeToken(ctx, ref, command, url)
	}
	return ""
}

func (a *Bots) evictDexOARSession(ctx context.Context, ref Ref) {
	if pool := a.existingDexOARPool(); pool != nil {
		pool.evictIdle(ctx, ref)
	}
}

func (a *Bots) evictDexOARBot(ctx context.Context, key string) {
	if pool := a.existingDexOARPool(); pool != nil {
		pool.evictBot(ctx, key)
	}
}

func (a *Bots) evictDexOARConverted(ctx context.Context, key string, ids []int64) {
	if pool := a.existingDexOARPool(); pool != nil {
		pool.evictConverted(ctx, key, ids)
	}
}

func (a *Bots) closeDexOARPool(ctx context.Context) {
	if pool := a.existingDexOARPool(); pool != nil {
		pool.closeAll(ctx)
	}
}
