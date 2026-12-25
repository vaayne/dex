package runner

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"uuid"

	"github.com/vaayne/dex/internal/runner/outbound"
)

type Preview struct {
	ID, Source, Target string
	Port, LocalPort    int
}

type previewSession struct {
	Preview
	relay *outbound.Preview
	stop  sync.Once
	done  chan struct{}
	ready bool
}

func (rt *Runners) Previews() []Preview {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	var list []Preview
	for _, p := range rt.previews {
		if p.ready {
			list = append(list, p.Preview)
		}
	}
	slices.SortFunc(list, func(a, b Preview) int {
		return cmp.Or(
			cmp.Compare(a.Source, b.Source),
			cmp.Compare(a.Port, b.Port),
			cmp.Compare(a.Target, b.Target),
			cmp.Compare(a.LocalPort, b.LocalPort),
			cmp.Compare(a.ID, b.ID),
		)
	})
	return list
}

func (rt *Runners) CreatePreview(ctx context.Context, source, target string, port int) (Preview, error) {
	if port < 1 || port > 65535 || source == target || source == "" || target == "" {
		return Preview{}, errors.New("select two different machines and a port from 1 to 65535")
	}
	rt.mu.Lock()
	a, b := rt.sessions[source].client, rt.sessions[target].client
	if a == nil || b == nil {
		rt.mu.Unlock()
		return Preview{}, outbound.ErrOffline
	}
	if !a.Info().HasCapability(outbound.CapPreview) || !b.Info().HasCapability(outbound.CapPreview) {
		rt.mu.Unlock()
		return Preview{}, errors.New("upgrade both agents for loopback previews")
	}
	if len(rt.previews) >= outbound.MaxPreviews {
		rt.mu.Unlock()
		return Preview{}, errors.New("stop a preview before starting another")
	}
	for _, other := range rt.previews {
		if other.Target == source && other.LocalPort == port {
			rt.mu.Unlock()
			return Preview{}, errors.New("cannot forward another preview")
		}
	}
	p := &previewSession{ID: uuid.NewV4().String(), Source: source, Target: target, Port: port, done: make(chan struct{})}
	p.relay = outbound.NewPreview(p.ID, a, b)
	if rt.previews == nil {
		rt.previews = make(map[string]*previewSession)
	}
	rt.previews[p.ID] = p
	rt.mu.Unlock()

	// Reserve both ends before activation. Another preview can start during bind.
	local, err := p.relay.Listen(ctx)
	if err == nil {
		rt.mu.Lock()
		p.LocalPort = local
		for _, other := range rt.previews {
			if other.Source == target && other.Port == local {
				err = errors.New("target port is already a preview source")
				break
			}
		}
		rt.mu.Unlock()
	}
	if err == nil {
		err = p.relay.Start(ctx, port)
	}
	rt.mu.Lock()
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && (rt.sessions[source].client != a || rt.sessions[target].client != b) {
		err = outbound.ErrOffline
	}
	p.ready = err == nil
	rt.mu.Unlock()
	if err != nil {
		rt.stopPreview(ctx, p)
		return Preview{}, err
	}
	go func() {
		select {
		case <-a.Done():
		case <-b.Done():
		case <-p.done:
			return
		}
		rt.stopPreview(ctx, p)
	}()
	return p.Preview, nil
}

func (rt *Runners) StopPreview(ctx context.Context, id string) {
	rt.mu.Lock()
	p := rt.previews[id]
	active := p != nil && p.ready
	rt.mu.Unlock()
	if active {
		rt.stopPreview(ctx, p)
	}
}

func (rt *Runners) stopPreview(ctx context.Context, p *previewSession) {
	p.stop.Do(func() {
		p.relay.Close(ctx)
		rt.mu.Lock()
		delete(rt.previews, p.ID)
		close(p.done)
		rt.mu.Unlock()
	})
}
