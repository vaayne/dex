package outbound

import (
	"context"
	"time"
)

func (m *machine) serveIdle(ctx context.Context, disconnected <-chan struct{}, idle IdleTask) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-disconnected:
			cancel()
		case <-ctx.Done():
		}
	}()

	timer := time.NewTimer(time.Until(idle.At))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-disconnected:
			return
		case <-timer.C:
		}

		next, abort := m.attemptIdle(ctx, idle.Attempt)
		if abort != nil {
			// Active slots are released before replies are sent. Wait for those
			// replies after closing admission under m.mu.
			m.calls.Wait()
			select {
			case <-ctx.Done():
				abort()
			case <-disconnected:
				abort()
			default:
			}
			return
		}
		if next.IsZero() {
			next = time.Now().Add(idle.RetryDelay)
		}
		timer.Reset(time.Until(next))
	}
}

func (m *machine) attemptIdle(ctx context.Context, attempt func(context.Context) (time.Time, func())) (time.Time, func()) {
	m.mu.Lock()
	if ctx.Err() != nil || len(m.active) != 0 || m.dexoar.Running() {
		m.mu.Unlock()
		return time.Time{}, nil
	}
	attemptCtx, cancel := context.WithCancel(ctx)
	m.cancelIdle = cancel
	m.mu.Unlock()
	defer cancel()

	next, abort := attempt(attemptCtx)
	m.mu.Lock()
	m.cancelIdle = nil
	drain := abort != nil && attemptCtx.Err() == nil
	if drain {
		m.draining = true
	}
	m.mu.Unlock()
	if abort != nil && !drain {
		abort()
		return time.Time{}, nil
	}
	return next, abort
}
