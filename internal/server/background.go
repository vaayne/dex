package server

import (
	"context"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/session"
)

func (h *handler) ListSessionProcesses(ctx context.Context, req api.ListSessionProcessesRequestObject) (api.ListSessionProcessesResponseObject, error) {
	rows, err := h.Sessions.ListProcessOverviews(ctx, botID(ctx), req.SessionId)
	if err != nil {
		return nil, err
	}
	out := make([]api.SessionProcess, len(rows))
	for i, row := range rows {
		out[i] = processResponse(row)
	}
	return api.ListSessionProcesses200JSONResponse{Processes: out}, nil
}

func (h *handler) StopSessionProcess(ctx context.Context, req api.StopSessionProcessRequestObject) (api.StopSessionProcessResponseObject, error) {
	if _, err := h.writableSession(ctx, req.SessionId); err != nil {
		return nil, err
	}
	row, err := h.Sessions.StopProcess(ctx, req.SessionId, req.ProcessId)
	if err != nil {
		return nil, err
	}
	return api.StopSessionProcess200JSONResponse(processResponse(row)), nil
}

func (h *handler) GetSessionProcessCommand(ctx context.Context, req api.GetSessionProcessCommandRequestObject) (api.GetSessionProcessCommandResponseObject, error) {
	if _, err := h.writableSession(ctx, req.SessionId); err != nil {
		return nil, err
	}
	command, err := h.Sessions.ProcessCommand(ctx, req.SessionId, req.ProcessId)
	if err != nil {
		return nil, err
	}
	return api.GetSessionProcessCommand200JSONResponse{
		Body:    api.BackgroundCommandDetail{Command: command},
		Headers: api.GetSessionProcessCommand200ResponseHeaders{CacheControl: "no-store"},
	}, nil
}

func (h *handler) GetSessionMonitorCommand(ctx context.Context, req api.GetSessionMonitorCommandRequestObject) (api.GetSessionMonitorCommandResponseObject, error) {
	if _, err := h.writableSession(ctx, req.SessionId); err != nil {
		return nil, err
	}
	command, err := h.Sessions.MonitorCommand(ctx, botID(ctx), req.SessionId, req.MonitorId)
	if err != nil {
		return nil, err
	}
	return api.GetSessionMonitorCommand200JSONResponse{
		Body:    api.BackgroundCommandDetail{Command: command},
		Headers: api.GetSessionMonitorCommand200ResponseHeaders{CacheControl: "no-store"},
	}, nil
}

func processResponse(p session.ProcessOverview) api.SessionProcess {
	return api.SessionProcess{Id: p.ID, State: api.SessionProcessState(p.State), StartedAt: p.StartedAt, EndedAt: p.EndedAt, ExitStatus: p.ExitStatus}
}
