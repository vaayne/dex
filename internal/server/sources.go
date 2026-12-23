package server

import (
	"context"

	"github.com/vaayne/dex/internal/api"
)

func (h *handler) GetSourceSession(ctx context.Context, req api.GetSourceSessionRequestObject) (api.GetSourceSessionResponseObject, error) {
	view, err := h.PluginHost.SourceSession(ctx, req.SourceId)
	return api.GetSourceSession200JSONResponse(view), err
}

func (h *handler) RetrySourceBatch(ctx context.Context, req api.RetrySourceBatchRequestObject) (api.RetrySourceBatchResponseObject, error) {
	if _, err := h.PluginHost.Source(ctx, req.SourceId); err != nil {
		return nil, err
	}
	if err := h.Sessions.RetryEventSession(ctx, req.SourceId); err != nil {
		return nil, err
	}
	source, err := h.PluginHost.Source(ctx, req.SourceId)
	if err != nil {
		return nil, err
	}
	return api.RetrySourceBatch200JSONResponse(source), nil
}
