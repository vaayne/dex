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

// dexOARSlotPhase is the mutually exclusive lifecycle stage of a pool slot.
type dexOARSlotPhase uint8

const (
	slotOpening dexOARSlotPhase = iota // exclusive cold open in flight (turn or compact)
	slotOpen                           // open slot outside cold-open/close transition
	slotClosing                        // close barrier active; CloseSession running
)

// dexOARSlot tracks one Ref. phase excludes illegal open/closing combinations;
// turnActive and compacting may both be true only for non-reject runtimes.
type dexOARSlot struct {
	phase          dexOARSlotPhase
	handle         *dexOARHandle
	turnActive     bool
	compacting     bool
	configuring    bool // only with turnActive && phase == slotOpen
	ephemeral      bool // cold compact handle; closed when compaction finishes
	evictOnRelease bool // close when the last concurrent user releases
	closeErr       error
	waitCh         chan struct{}
}

// removable reports whether the slot can be deleted from the pool map.
func (s *dexOARSlot) removable() bool {
	return s.phase == slotOpen && s.handle == nil && !s.turnActive && !s.compacting && !s.configuring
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

// All *Locked helpers follow one convention: caller holds p.mu on entry and
// p.mu is held again on return (channel waits release p.mu in between).

func (p *dexOARPool) notifyAndMaybeRemoveLocked(ref Ref, slot *dexOARSlot) {
	if p.slots[ref] == slot && slot.removable() {
		delete(p.slots, ref)
		slot.notifyLocked(false)
		return
	}
	slot.notifyLocked(p.slots[ref] == slot)
}

func (p *dexOARPool) beginCloseLocked(slot *dexOARSlot, h *dexOARHandle) {
	if slot.handle == h {
		slot.handle = nil
	}
	if h != nil {
		h.stopIdleTimer()
	}
	slot.phase = slotClosing
}

func (p *dexOARPool) endCloseLocked(ref Ref, slot *dexOARSlot, h *dexOARHandle, closeErr error) {
	slot.closeErr = poolCloseError(closeErr, h)
	if slot.phase == slotClosing {
		slot.phase = slotOpen
	}
	p.notifyAndMaybeRemoveLocked(ref, slot)
}

// waitSlotLocked waits on slot.waitCh without holding p.mu and returns with
// p.mu held. Non-ignorable close errors are redacted and propagated.
func (p *dexOARPool) waitSlotLocked(ctx context.Context, slot *dexOARSlot, extraIDs ...string) error {
	wait := slot.waitCh
	p.mu.Unlock()
	var err error
	select {
	case <-wait:
	case <-ctx.Done():
		err = ctx.Err()
	}
	p.mu.Lock()
	if err != nil {
		return err
	}
	if slot.closeErr != nil && !isIgnorableDexOARCloseErr(slot.closeErr) {
		return poolCloseError(slot.closeErr, nil, extraIDs...)
	}
	return nil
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
			slot = &dexOARSlot{phase: slotOpening, turnActive: true, waitCh: make(chan struct{})}
			p.slots[ref] = slot
			p.mu.Unlock()
			return slot, nil, false, nil
		}
		if slot.phase != slotOpen || slot.configuring || slot.compacting {
			err := p.waitSlotLocked(ctx, slot, fp.externalID)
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
			p.beginCloseLocked(slot, h)
			p.mu.Unlock()
			closeErr := h.close(ctx)
			p.mu.Lock()
			p.endCloseLocked(ref, slot, h, closeErr)
			p.mu.Unlock()
			if closeErr != nil && !isIgnorableDexOARCloseErr(closeErr) {
				return nil, nil, false, poolCloseError(closeErr, h, fp.externalID)
			}
			if closeErr != nil {
				slog.WarnContext(ctx, "close idle OAR session", "provider", h.fp.providerID, "err", poolCloseError(closeErr, h))
			}
			continue
		}
		// Empty idle slot left from an interrupted lifecycle: take it over in place.
		slot.phase = slotOpening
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
	slot.configuring = false
	slot.turnActive = true
	if h == nil {
		slot.phase = slotOpening
		slot.notifyLocked(true)
		p.mu.Unlock()
		return nil
	}
	p.beginCloseLocked(slot, h)
	p.mu.Unlock()
	closeErr := h.close(ctx)
	p.mu.Lock()
	// Keep exclusive cold-open ownership before the next OpenSession.
	slot.phase = slotOpening
	slot.closeErr = poolCloseError(closeErr, h)
	if isIgnorableDexOARCloseErr(closeErr) {
		slot.closeErr = nil
	}
	p.notifyAndMaybeRemoveLocked(ref, slot)
	p.mu.Unlock()
	if closeErr != nil && !isIgnorableDexOARCloseErr(closeErr) {
		return poolCloseError(closeErr, h)
	}
	return nil
}

func (p *dexOARPool) completeTurnOpen(ctx context.Context, ref Ref, slot *dexOARSlot, handle *dexOARHandle, independent bool) bool {
	p.mu.Lock()
	if p.closed || p.slots[ref] != slot || slot.phase != slotOpening {
		p.mu.Unlock()
		_ = handle.close(context.WithoutCancel(ctx))
		return false
	}
	handle.independent = independent
	slot.handle = handle
	slot.phase = slotOpen
	slot.configuring = false
	slot.turnActive = true
	slot.ephemeral = false
	slot.closeErr = nil
	slot.notifyLocked(true)
	p.mu.Unlock()
	return true
}

func (p *dexOARPool) abortTurnOpen(ctx context.Context, ref Ref, slot *dexOARSlot, pending ...*dexOARHandle) {
	p.mu.Lock()
	if p.slots[ref] != slot {
		p.mu.Unlock()
		return
	}
	h := slot.handle
	if h == nil && len(pending) > 0 {
		h = pending[0]
	}
	slot.handle = nil
	slot.turnActive = false
	slot.configuring = false
	slot.compacting = false
	slot.ephemeral = false
	if h == nil {
		slot.phase = slotOpen
		p.notifyAndMaybeRemoveLocked(ref, slot)
		p.mu.Unlock()
		return
	}
	// Close a late OpenSession handle behind the closing barrier. The original
	// open error (e.g. context.Canceled) is preserved for the caller, so do not
	// propagate closeErr to other waiters on this slot.
	p.beginCloseLocked(slot, h)
	p.mu.Unlock()
	_ = h.close(context.WithoutCancel(ctx))
	p.mu.Lock()
	slot.phase = slotOpen
	slot.closeErr = nil
	p.notifyAndMaybeRemoveLocked(ref, slot)
	p.mu.Unlock()
}

// settleSlotLocked decides whether the slot can park, close, or defer to another
// concurrent owner. Caller holds p.mu and releases it before invoking the returned
// closure (nil means settlement is already complete).
func (p *dexOARPool) settleSlotLocked(ctx context.Context, ref Ref, slot *dexOARSlot, keep bool, fallback *dexOARHandle) func() error {
	if !keep {
		slot.evictOnRelease = true
	}
	if slot.phase == slotClosing || slot.turnActive || slot.compacting {
		// Another owner (closing, active turn, or running compact) settles last.
		slot.notifyLocked(true)
		return nil
	}
	if p.closed || slot.evictOnRelease || slot.ephemeral || !keep || slot.handle == nil {
		h := slot.handle
		if h == nil {
			h = fallback
		}
		if h == nil {
			slot.phase = slotOpen
			p.notifyAndMaybeRemoveLocked(ref, slot)
			return nil
		}
		p.beginCloseLocked(slot, h)
		return func() error {
			err := h.close(ctx)
			p.mu.Lock()
			p.endCloseLocked(ref, slot, h, err)
			p.mu.Unlock()
			return err
		}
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
	return nil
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
	settle := p.settleSlotLocked(ctx, ref, slot, keep, handle)
	p.mu.Unlock()
	if settle != nil {
		return settle()
	}
	return nil
}

func (p *dexOARPool) evictIfIdle(ctx context.Context, ref Ref, slot *dexOARSlot, target *dexOARHandle) {
	p.mu.Lock()
	if p.slots[ref] != slot || slot.handle != target || slot.phase != slotOpen || slot.turnActive || slot.compacting || slot.configuring {
		p.mu.Unlock()
		return
	}
	p.beginCloseLocked(slot, target)
	p.mu.Unlock()
	err := target.close(ctx)
	p.mu.Lock()
	p.endCloseLocked(ref, slot, target, err)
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
	if slot.phase != slotOpen || slot.turnActive || slot.compacting || slot.configuring {
		slot.evictOnRelease = true
		p.mu.Unlock()
		return
	}
	h := slot.handle
	p.beginCloseLocked(slot, h)
	p.mu.Unlock()
	var err error
	if h != nil {
		err = h.close(ctx)
	}
	p.mu.Lock()
	p.endCloseLocked(ref, slot, h, err)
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
		if slot.phase != slotOpen || slot.handle == nil || slot.turnActive || slot.compacting || slot.configuring {
			continue
		}
		if !match(ref, slot, slot.handle) {
			continue
		}
		h := slot.handle
		p.beginCloseLocked(slot, h)
		jobs = append(jobs, job{ref: ref, slot: slot, h: h})
	}
	p.mu.Unlock()

	for _, j := range jobs {
		err := j.h.close(ctx)
		p.mu.Lock()
		p.endCloseLocked(j.ref, j.slot, j.h, err)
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
		if slot.phase == slotClosing {
			closingWaits = append(closingWaits, slot.waitCh)
			continue
		}
		if slot.handle == nil {
			slot.notifyLocked(true)
			continue
		}
		h := slot.handle
		p.beginCloseLocked(slot, h)
		jobs = append(jobs, job{ref: ref, slot: slot, h: h})
	}
	p.mu.Unlock()

	for _, j := range jobs {
		err := j.h.close(ctx)
		p.mu.Lock()
		j.slot.closeErr = poolCloseError(err, j.h)
		j.slot.phase = slotOpen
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
		if slot != nil && slot.compacting && !slot.ephemeral && slot.phase != slotClosing {
			waitCh := slot.waitCh
			p.mu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return ""
			}
		}
		if p.closed || slot == nil || slot.phase != slotOpen || slot.configuring || slot.turnActive || slot.compacting || slot.ephemeral || slot.handle == nil || !slot.handle.mcpReady {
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
	if slot == nil || slot.phase != slotOpen || slot.ephemeral || slot.handle == nil {
		return nil, false, false
	}
	return slot.handle, slot.turnActive, true
}

func (p *dexOARPool) steerTarget(ref Ref) (*dexOARHandle, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	slot := p.slots[ref]
	if slot == nil || slot.phase != slotOpen || slot.ephemeral || slot.handle == nil || !slot.turnActive {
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
			slot = &dexOARSlot{phase: slotOpening, compacting: true, ephemeral: true, waitCh: make(chan struct{})}
			p.slots[ref] = slot
			p.mu.Unlock()
			return slot, nil, true, nil
		}
		if slot.phase == slotClosing {
			err := p.waitSlotLocked(ctx, slot, externalID)
			p.mu.Unlock()
			if err != nil {
				return nil, nil, false, err
			}
			continue
		}
		// Different busy policy from acquireForTurn: never wait on an open or
		// configuration in progress, and never compact twice concurrently.
		if slot.phase == slotOpening || slot.configuring || slot.compacting {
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
			p.beginCloseLocked(slot, h)
			p.mu.Unlock()
			closeErr := h.close(ctx)
			p.mu.Lock()
			p.endCloseLocked(ref, slot, h, closeErr)
			p.mu.Unlock()
			if closeErr != nil && !isIgnorableDexOARCloseErr(closeErr) {
				return nil, nil, false, poolCloseError(closeErr, h, externalID)
			}
			continue
		}
		// Empty idle slot: occupy for cold compact.
		slot.phase = slotOpening
		slot.compacting = true
		slot.ephemeral = true
		slot.turnActive = false
		slot.configuring = false
		slot.evictOnRelease = false
		slot.closeErr = nil
		p.mu.Unlock()
		return slot, nil, true, nil
	}
}

func (p *dexOARPool) completeColdCompactOpen(ctx context.Context, ref Ref, slot *dexOARSlot, tempHandle *dexOARHandle) {
	p.mu.Lock()
	if p.slots[ref] == slot && slot.phase == slotOpening {
		slot.handle = tempHandle
		slot.phase = slotOpen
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
	if p.slots[ref] != slot {
		h := slot.handle
		p.mu.Unlock()
		if h != nil {
			return h.close(ctx)
		}
		return nil
	}
	if slot.phase == slotOpening {
		slot.phase = slotOpen
	}
	slot.compacting = false
	settle := p.settleSlotLocked(ctx, ref, slot, keep, nil)
	p.mu.Unlock()
	if settle != nil {
		return settle()
	}
	return nil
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
