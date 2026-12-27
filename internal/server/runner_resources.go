package server

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
	"github.com/vaayne/dex/internal/runner/resources"
)

type sampleGate struct {
	mu              sync.Mutex
	active          map[string]bool
	localGeneration string
}

// Keep a slot through RPC cancellation, which can outlive the HTTP deadline.
func (g *sampleGate) enter(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active == nil {
		g.active = make(map[string]bool)
		g.localGeneration = uuid.NewV4().String()
	}
	if len(g.active) >= 8 || g.active[id] {
		return false
	}
	g.active[id] = true
	return true
}

func (g *sampleGate) leave(id string) {
	g.mu.Lock()
	delete(g.active, id)
	g.mu.Unlock()
}

func (h *handler) GetRunnerResources(ctx context.Context, req api.GetRunnerResourcesRequestObject) (api.GetRunnerResourcesResponseObject, error) {
	return h.runnerResources(ctx, req.RunnerId, "")
}

func (h *handler) runnerResources(ctx context.Context, id, owner string) (api.GetRunnerResourcesResponseObject, error) {
	unavailable := api.GetRunnerResources503JSONResponse{Error: "No current sample available."}
	var client *outbound.Client
	if id != runner.LocalID || owner != "" {
		if owner == "" {
			env, ok, err := findRunner(ctx, h, id)
			if err != nil {
				return nil, err
			}
			if !ok || env.Kind != runner.KindRunner {
				return api.GetRunnerResourcesdefaultJSONResponse{StatusCode: http.StatusNotFound, Body: api.Error{Error: "Only Local and Machines report resources."}}, nil
			}
		}
		if h.Runners == nil {
			return unavailable, nil
		}
		var err error
		if owner != "" {
			client, err = h.Runners.PersonalConnection(ctx, owner, id)
		} else {
			client, err = h.Runners.Connection(ctx, id)
		}
		if errors.Is(err, runner.ErrUnavailable) {
			return unavailable, nil
		}
		if err != nil {
			return nil, err
		}
		if !client.Info().HasCapability(outbound.CapResources) {
			return unavailable, nil
		}
	}
	if !h.samples.enter(id) {
		return unavailable, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	result := make(chan resources.Snapshot, 1)
	go func() {
		defer h.samples.leave(id)
		defer close(result)
		var sample resources.Snapshot
		if client == nil {
			sample = resources.Read(filepath.Join(h.DataDir, "agents"))
			sample.Generation = h.samples.localGeneration
		} else {
			if err := client.Call(ctx, outbound.CapResources, &outbound.Identity{}, &sample); err != nil {
				return
			}
			sample.Generation = client.Generation()
		}
		result <- sample
	}()
	select {
	case <-ctx.Done():
		return unavailable, nil
	case sample, ok := <-result:
		if !ok || sample.Validate() != nil || ctx.Err() != nil {
			return unavailable, nil
		}
		if owner != "" {
			if err := h.Runners.CheckPersonalSession(ctx, owner, id, client); err != nil {
				return unavailable, nil
			}
		} else if client != nil {
			current, err := h.Runners.Connection(ctx, id)
			if err != nil || current != client {
				return unavailable, nil
			}
		}
		return api.GetRunnerResources200JSONResponse(sample), nil
	}
}
