package server

import (
	"context"
	"net/http"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/runner/outbound"
	"github.com/recally-io/dex/internal/settings"
)

func (h *handler) GetRunnerDesktop(ctx context.Context, req api.GetRunnerDesktopRequestObject) (api.GetRunnerDesktopResponseObject, error) {
	if req.RunnerId == runner.LocalID {
		return api.GetRunnerDesktop200JSONResponse(runnerDesktopView(outbound.DesktopStatus(ctx))), nil
	}
	if h.Runners == nil {
		return api.GetRunnerDesktop200JSONResponse{Supported: false, Running: false}, nil
	}
	env, ok, err := findRunner(ctx, h, req.RunnerId)
	if err != nil {
		return nil, err
	}
	if !ok || env.Kind != runner.KindRunner {
		return api.GetRunnerDesktopdefaultJSONResponse{StatusCode: http.StatusNotFound, Body: api.Error{Error: "remote desktop is only available for outbound Runners"}}, nil
	}
	status, err := h.Runners.DesktopStatus(ctx, req.RunnerId)
	if err != nil {
		return nil, err
	}
	return api.GetRunnerDesktop200JSONResponse(runnerDesktopView(status)), nil
}

func findRunner(ctx context.Context, h *handler, id string) (settings.Runner, bool, error) {
	envs, err := h.Settings.ListRunners(ctx)
	if err != nil {
		return settings.Runner{}, false, err
	}
	for _, env := range envs {
		if env.ID == id {
			return env, true, nil
		}
	}
	return settings.Runner{}, false, nil
}

func runnerDesktopView(status outbound.Desktop) api.RunnerDesktop {
	out := api.RunnerDesktop{
		Supported:     status.Supported,
		Running:       status.Running,
		Hint:          optional(status.Hint),
		Hostname:      optional(status.Hostname),
		TailRemoteUrl: optional(status.TailRemoteURL),
	}
	if len(status.Addresses) > 0 {
		addresses := make([]api.DesktopAddress, 0, len(status.Addresses))
		for _, address := range status.Addresses {
			addresses = append(addresses, api.DesktopAddress{Kind: api.DesktopAddressKind(address.Kind), Url: address.URL})
		}
		out.Addresses = &addresses
	}
	return out
}
