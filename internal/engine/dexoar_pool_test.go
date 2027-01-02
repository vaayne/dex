package engine

import "context"

// Test-only helpers for tests that seed an already-open handle directly.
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
	slot.phase = slotOpen
	slot.configuring = false
	slot.turnActive = true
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
