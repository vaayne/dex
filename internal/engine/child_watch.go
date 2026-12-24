package engine

import (
	"context"
	"sync"

	"github.com/Pi-in-Go/PiG/chord"
	"github.com/Pi-in-Go/PiG/durable/harness"
)

type childActivityWatch struct {
	requests          map[string]bool
	closing           bool
	cancel            context.CancelFunc
	done              chan struct{}
	running, observed bool
}

// startActivityWatch shares an activity watch across queued inputs. Replays do not own a second
// reference. The first input's settlement must not stop observation of the next input.
func (a *Bots) startActivityWatch(ctx context.Context, ref Ref, conversation harness.Conversation, input Input) (func(), error) {
	for {
		a.mu.Lock()
		prior := a.activityWatches[ref]
		if prior != nil && prior.closing {
			a.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-prior.done:
				continue
			}
		}
		if prior != nil {
			if prior.requests[input.RequestID] {
				a.mu.Unlock()
				return func() {}, nil
			}
			prior.requests[input.RequestID] = true
			a.mu.Unlock()
			return func() { a.releaseActivityWatch(prior, input.RequestID) }, nil
		}
		watchCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		owned := &childActivityWatch{requests: map[string]bool{input.RequestID: true}, cancel: cancel, done: make(chan struct{})}
		a.activityWatches[ref] = owned
		a.mu.Unlock()
		// Only attachment belongs to admission. The watch lives until settlement.
		stop := context.AfterFunc(ctx, cancel)
		native, err := conversation.Watch(watchCtx, nil)
		stop()
		if err != nil {
			cancel()
			a.mu.Lock()
			delete(a.activityWatches, ref)
			close(owned.done)
			a.mu.Unlock()
			return nil, err
		}
		update := func(view harness.ConversationView) error {
			running, err := a.updateActivity(ref, view, activityNow())
			if err != nil {
				return err
			}
			a.mu.Lock()
			changed := !owned.observed || owned.running != running
			owned.running, owned.observed = running, true
			a.mu.Unlock()
			if changed {
				if input.Changed != nil {
					input.Changed()
				}
			}
			return nil
		}
		if err := update(native.Value()); err != nil {
			cancel()
			_, _ = native.Stop()
			a.mu.Lock()
			delete(a.activityWatches, ref)
			close(owned.done)
			a.mu.Unlock()
			return nil, err
		}
		var delivery sync.Mutex
		closed := false
		native.Start(func(_ context.Context, call chord.WatchCall[harness.ConversationView]) error {
			if call.Kind != chord.WatchCallValue {
				cancel()
				return call.Error
			}
			chord.DeliveryEntered()
			delivery.Lock()
			defer delivery.Unlock()
			if closed {
				return watchCtx.Err()
			}
			err := update(call.Value)
			if err != nil {
				cancel()
			}
			return err
		})
		go func() {
			defer close(owned.done)
			select {
			case <-watchCtx.Done():
			case <-native.Closed():
			}
			cancel()
			_, _ = native.Stop()
			delivery.Lock()
			closed = true
			delivery.Unlock()
			a.mu.Lock()
			delete(a.activity, ref)
			if a.activityWatches[ref] == owned {
				delete(a.activityWatches, ref)
			}
			a.mu.Unlock()
			if input.Changed != nil {
				input.Changed()
			}
		}()
		return func() { a.releaseActivityWatch(owned, input.RequestID) }, nil
	}
}

func (a *Bots) releaseActivityWatch(owned *childActivityWatch, request string) {
	a.mu.Lock()
	delete(owned.requests, request)
	stop := len(owned.requests) == 0
	if stop {
		owned.closing = true
	}
	a.mu.Unlock()
	if stop {
		owned.cancel()
		<-owned.done
	}
}

// ChildRunning reads the existing child observation. It never opens an execution or reads its history.
func (a *Bots) ChildRunning(ref Ref) (running, available bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w := a.activityWatches[ref]
	if w == nil || w.closing || !w.observed {
		return false, false
	}
	return w.running, true
}
