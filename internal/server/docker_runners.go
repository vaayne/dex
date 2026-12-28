package server

import (
	"context"
	"fmt"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/task"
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
			RunnerId: host.RunnerID, Name: host.Name, Online: host.Online,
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

func (h *handler) CreateDockerRunner(ctx context.Context, req api.CreateDockerRunnerRequestObject) (api.CreateDockerRunnerResponseObject, error) {
	service, err := h.dockerRunners()
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, errInvalid
	}
	item, err := service.Create(ctx, runner.DockerInstanceInput{
		HostID: req.Body.HostId, Name: deref(req.Body.Name), ImageID: req.Body.ImageId,
		Cpus: req.Body.Cpus, MemoryMB: req.Body.MemoryMb,
	})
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
	if err := service.Destroy(ctx, req.RunnerId, req.Params.Force != nil && *req.Params.Force); err != nil {
		return nil, err
	}
	h.runnerChanged(ctx, req.RunnerId)
	return api.DestroyDockerRunner204Response{}, nil
}

func (h *handler) PreflightDockerRunner(ctx context.Context, req api.PreflightDockerRunnerRequestObject) (api.PreflightDockerRunnerResponseObject, error) {
	service, err := h.dockerRunners()
	if err != nil {
		return nil, err
	}
	check, err := service.Preflight(ctx, req.RunnerId)
	if err != nil {
		return nil, err
	}
	out := api.PreflightDockerRunner200JSONResponse{
		Status: api.DockerRunnerPreflightStatus("checked"), Reason: optional(check.Reason),
		ActiveTasks: check.ActiveTasks, ActiveSessions: check.ActiveSessions,
		Workspaces: make([]api.DockerRunnerWorkspaceCheck, len(check.Workspaces)),
	}
	if check.Reason != "" {
		out.Status = api.DockerRunnerPreflightStatus("unverified")
	}
	for i, workspace := range check.Workspaces {
		out.Workspaces[i] = api.DockerRunnerWorkspaceCheck{
			Path: workspace.Path, Reason: optional(workspace.Reason),
			Modified: workspace.Modified, Untracked: workspace.Untracked, Unpushed: workspace.Unpushed,
		}
	}
	return out, nil
}

func dockerRunnerView(item runner.DockerInstance) api.DockerRunnerInstance {
	out := api.DockerRunnerInstance{
		RunnerId: item.RunnerID, HostId: item.HostID, ContainerId: item.ContainerID,
		Name: item.Name, ImageId: item.ImageID, CreatedAt: item.CreatedAt,
		Phase: api.DockerRunnerInstancePhase(item.Phase), State: item.State, Online: item.Online,
	}
	out.IdleStopMinutes = new(item.IdleStopMinutes)
	out.StopReason = new(api.DockerRunnerInstanceStopReason(item.StopReason))
	if item.TaskNumber > 0 {
		out.TaskKey = new(task.FormatKey(item.TaskNumber))
	}
	if item.Cpus > 0 {
		out.Cpus = new(item.Cpus)
	}
	if item.MemoryMb > 0 {
		out.MemoryMb = new(item.MemoryMb)
	}
	return out
}
