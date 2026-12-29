package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/runner"
)

func (h *handler) dockerRunners() (*runner.DockerRunners, error) {
	if h.Token == "" || h.Envs == nil {
		return nil, fmt.Errorf("%w: Docker Runner management requires Owner authentication", runner.ErrRunnerDenied)
	}
	return h.Envs.Docker(), nil
}

func (h *handler) ListDockerRunnerHosts(ctx context.Context, _ api.ListDockerRunnerHostsRequestObject) (api.ListDockerRunnerHostsResponseObject, error) {
	service, err := h.dockerRunners()
	if err != nil {
		return nil, err
	}
	hosts, candidates, err := service.Hosts(ctx)
	if err != nil {
		return nil, err
	}
	out := api.ListDockerRunnerHosts200JSONResponse{
		Hosts:      make([]api.DockerRunnerHost, len(hosts)),
		Candidates: make([]api.DockerRunnerHostCandidate, len(candidates)),
	}
	for i, host := range hosts {
		out.Hosts[i] = api.DockerRunnerHost{
			RunnerId: host.RunnerID, Name: host.Name, Online: host.Online, Paired: host.Paired,
			ImageId: host.ImageID, Origin: host.Origin, InstanceCount: host.InstanceCount,
		}
	}
	for i, candidate := range candidates {
		out.Candidates[i] = api.DockerRunnerHostCandidate{RunnerId: candidate.ID, Name: candidate.Name}
	}
	return out, nil
}

func (h *handler) ConfigureDockerRunnerHost(ctx context.Context, req api.ConfigureDockerRunnerHostRequestObject) (api.ConfigureDockerRunnerHostResponseObject, error) {
	service, err := h.dockerRunners()
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, errInvalid
	}
	if err := service.Configure(ctx, req.RunnerId, req.Body.ImageId, req.Body.Origin); err != nil {
		return nil, err
	}
	return api.ConfigureDockerRunnerHost200JSONResponse(*req.Body), nil
}

func (h *handler) DisableDockerRunnerHost(ctx context.Context, req api.DisableDockerRunnerHostRequestObject) (api.DisableDockerRunnerHostResponseObject, error) {
	service, err := h.dockerRunners()
	if err != nil {
		return nil, err
	}
	if err := service.Disable(ctx, req.RunnerId); err != nil {
		return nil, err
	}
	return api.DisableDockerRunnerHost204Response{}, nil
}

func (h *handler) CheckDockerRunnerHost(ctx context.Context, req api.CheckDockerRunnerHostRequestObject) (api.CheckDockerRunnerHostResponseObject, error) {
	service, err := h.dockerRunners()
	if err != nil {
		return nil, err
	}
	var imageID string
	if req.Body != nil {
		imageID = deref(req.Body.ImageId)
	}
	res, err := service.CheckHost(ctx, req.RunnerId, imageID)
	if err != nil {
		return nil, err
	}
	blockers := res.Blockers
	if blockers == nil {
		blockers = []string{}
	}
	return api.CheckDockerRunnerHost200JSONResponse{
		Ready:          res.Ready,
		Online:         res.Online,
		Paired:         res.Paired,
		Configured:     res.Configured,
		LinuxAgent:     res.LinuxAgent,
		RootlessDocker: res.RootlessDocker,
		ImagePresent:   res.ImagePresent,
		Blockers:       blockers,
		Message:        res.Message,
	}, nil
}

func (h *handler) CreateDockerRunner(ctx context.Context, req api.CreateDockerRunnerRequestObject) (api.CreateDockerRunnerResponseObject, error) {
	service, err := h.dockerRunners()
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, errInvalid
	}
	item, err := service.Create(ctx, req.Body.HostId)
	if err != nil {
		return nil, err
	}
	h.runnerChanged(ctx, item.RunnerID)
	return api.CreateDockerRunner201JSONResponse(dockerRunnerView(item)), nil
}

func (h *handler) ListDockerRunners(ctx context.Context, _ api.ListDockerRunnersRequestObject) (api.ListDockerRunnersResponseObject, error) {
	service, err := h.dockerRunners()
	if err != nil {
		return nil, err
	}
	items, err := service.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.DockerRunnerInstance, len(items))
	for i, item := range items {
		out[i] = dockerRunnerView(item)
	}
	return api.ListDockerRunners200JSONResponse{Runners: out}, nil
}

func (h *handler) GetDockerRunner(ctx context.Context, req api.GetDockerRunnerRequestObject) (api.GetDockerRunnerResponseObject, error) {
	service, err := h.dockerRunners()
	if err != nil {
		return nil, err
	}
	item, err := service.Get(ctx, req.RunnerId)
	if err != nil {
		return nil, err
	}
	return api.GetDockerRunner200JSONResponse(dockerRunnerView(item)), nil
}

func (h *handler) StartDockerRunner(ctx context.Context, req api.StartDockerRunnerRequestObject) (api.StartDockerRunnerResponseObject, error) {
	item, err := h.setDockerRunnerRunning(ctx, req.RunnerId, true)
	if err != nil {
		return nil, err
	}
	return api.StartDockerRunner200JSONResponse(item), nil
}

func (h *handler) StopDockerRunner(ctx context.Context, req api.StopDockerRunnerRequestObject) (api.StopDockerRunnerResponseObject, error) {
	item, err := h.setDockerRunnerRunning(ctx, req.RunnerId, false)
	if err != nil {
		return nil, err
	}
	return api.StopDockerRunner200JSONResponse(item), nil
}

func (h *handler) setDockerRunnerRunning(ctx context.Context, id string, running bool) (api.DockerRunnerInstance, error) {
	service, err := h.dockerRunners()
	if err != nil {
		return api.DockerRunnerInstance{}, err
	}
	item, err := service.SetRunning(ctx, id, running)
	return dockerRunnerView(item), err
}

func (h *handler) DestroyDockerRunner(ctx context.Context, req api.DestroyDockerRunnerRequestObject) (api.DestroyDockerRunnerResponseObject, error) {
	service, err := h.dockerRunners()
	if err != nil {
		return nil, err
	}
	if err := service.Destroy(ctx, req.RunnerId); err != nil {
		if errors.Is(err, runner.ErrDockerConflict) {
			// Dex cannot confirm cleanup yet. The deleting record remains available for retry.
			return nil, fmt.Errorf("%w: %s", runner.ErrDockerUnavailable, err.Error())
		}
		return nil, err
	}
	h.runnerChanged(ctx, req.RunnerId)
	return api.DestroyDockerRunner204Response{}, nil
}

func dockerRunnerView(item runner.DockerInstance) api.DockerRunnerInstance {
	return api.DockerRunnerInstance{
		RunnerId: item.RunnerID, HostId: item.HostID, ContainerId: item.ContainerID,
		Phase: api.DockerRunnerInstancePhase(item.Phase), State: item.State, Online: item.Online,
	}
}
