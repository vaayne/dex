package server

import (
	"context"

	"github.com/vaayne/dex/internal/api"
)

func (h *handler) GetToolModels(ctx context.Context, req api.GetToolModelsRequestObject) (api.GetToolModelsResponseObject, error) {
	models, err := h.Settings.ToolModels(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	return api.GetToolModels200JSONResponse(models), nil
}

func (h *handler) SetToolModel(ctx context.Context, req api.SetToolModelRequestObject) (api.SetToolModelResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	b := req.Body
	if err := h.Settings.SetToolModel(ctx, req.BotId, b.Slot, b.Provider, b.ModelId); err != nil {
		return nil, err
	}
	return api.SetToolModel204Response{}, nil
}
