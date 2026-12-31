package engine

import (
	"context"
	"fmt"
	"sync"
)

// DeleteLease holds the runtime slot while control commits or aborts a Bot deletion.
// A caller must resolve the lease even if Context is canceled by shutdown.
type DeleteLease struct {
	bots     *Bots
	id       string
	opening  *botOpening
	ctx      context.Context
	once     sync.Once
	closeErr error
}

func (l *DeleteLease) Context() context.Context { return l.ctx }

func (a *Bots) ReserveDelete(ctx context.Context, id string) (*DeleteLease, error) {
	if !botIDPattern.MatchString(id) || id == "default" {
		return nil, ErrInvalidInput
	}
	if _, _, err := a.ensureShared(ctx); err != nil {
		return nil, err
	}
	a.mu.Lock()
	if a.closed || a.paused || a.opening[id] != nil || a.busy[id] != 0 {
		a.mu.Unlock()
		return nil, ErrBusy
	}
	if _, deleted := a.deleted[id]; deleted {
		a.mu.Unlock()
		return nil, ErrItemNotFound
	}
	ctx, cancel := context.WithCancel(ctx)
	lease := a.reserveDeleteLocked(ctx, cancel, id)
	res := a.resources[id]
	_ = res
	a.mu.Unlock()
	if busy, err := a.nativeBusy(ctx, &id); err != nil {
		lease.Abort()
		return nil, fmt.Errorf("%w: the native queue cannot be checked", ErrBusy)
	} else if busy {
		lease.Abort()
		return nil, fmt.Errorf("%w: native work waits or runs", ErrBusy)
	}
	if err := ctx.Err(); err != nil {
		lease.Abort()
		return nil, err
	}
	return lease, nil
}

func (a *Bots) reserveDeleteLocked(ctx context.Context, cancel context.CancelFunc, id string) *DeleteLease {
	opening := &botOpening{done: make(chan struct{}), cancel: cancel, resetting: true}
	a.opening[id] = opening
	a.trackLocked(id)
	return &DeleteLease{bots: a, id: id, opening: opening, ctx: ctx}
}

func (l *DeleteLease) finish() {
	l.bots.finishOpening(l.id, l.opening)
	l.bots.end(l.id)
}

func (l *DeleteLease) Abort() {
	l.once.Do(l.finish)
}

// CommitClose makes the Bot unreachable before closing anything. On failure, its resource stays
// unreachable but attached to the Engine so the next reconciliation can retry closing it.
func (l *DeleteLease) CommitClose(ctx context.Context) error {
	l.once.Do(func() {
		defer l.finish()
		a := l.bots
		a.mu.Lock()
		a.markDeletedLocked(l.id)
		res := a.resources[l.id]
		a.mu.Unlock()
		a.evictDexOARBot(ctx, l.id)
		if res != nil {
			if err := res.closeExtras(ctx); err != nil {
				l.closeErr = err
				return
			}
		}
		a.mu.Lock()
		delete(a.resources, l.id)
		a.clearBotUsageCacheLocked(l.id)
		a.mu.Unlock()
	})
	return l.closeErr
}

func (a *Bots) markDeletedLocked(id string) {
	a.deleted[id] = struct{}{}
	delete(a.dirty, id)
	delete(a.refused, id)
	a.ownersMu.Lock()
	for conv, owner := range a.owners {
		if owner == id {
			delete(a.owners, conv)
		}
	}
	a.ownersMu.Unlock()
}

// MarkDeleted installs the durable deletion marker during startup, before any Bot can open.
func (a *Bots) MarkDeleted(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.markDeletedLocked(id)
}

func (a *Bots) CloseDeletedBot(ctx context.Context, id string) error {
	a.mu.Lock()
	if a.closed || a.opening[id] != nil || a.busy[id] != 0 {
		a.mu.Unlock()
		return ErrBusy
	}
	if _, deleted := a.deleted[id]; !deleted {
		a.mu.Unlock()
		return ErrInvalidInput
	}
	ctx, cancel := context.WithCancel(ctx)
	l := a.reserveDeleteLocked(ctx, cancel, id)
	a.mu.Unlock()
	return l.CommitClose(ctx)
}
