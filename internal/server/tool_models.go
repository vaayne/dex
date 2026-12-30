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
	if req.Body == nil || req.Body.Provider == nil || req.Body.ModelId == nil {
		return nil, errInvalid
	}
	b := req.Body
	var err error
	if b.Inherit != nil && *b.Inherit {
		if *b.Provider != "" || *b.ModelId != "" {
			return nil, errInvalid
		}
		err = h.Settings.InheritToolModel(ctx, req.BotId, b.Slot)
	} else {
		err = h.Settings.SetToolModel(ctx, req.BotId, b.Slot, *b.Provider, *b.ModelId)
	}
	if err != nil {
		return nil, err
	}
	return api.SetToolModel204Response{}, nil
}

func (h *handler) GetGlobalToolModels(ctx context.Context, _ api.GetGlobalToolModelsRequestObject) (api.GetGlobalToolModelsResponseObject, error) {
	models, err := h.Settings.GlobalToolModels(ctx)
	if err != nil {
		return nil, err
	}
	return api.GetGlobalToolModels200JSONResponse(models), nil
}

func (h *handler) SetGlobalToolModel(ctx context.Context, req api.SetGlobalToolModelRequestObject) (api.SetGlobalToolModelResponseObject, error) {
	b := req.Body
	if b == nil || b.Provider == nil || b.ModelId == nil || b.Inherit != nil && *b.Inherit {
		return nil, errInvalid
	}
	if err := h.Settings.SetGlobalToolModel(ctx, b.Slot, *b.Provider, *b.ModelId); err != nil {
		return nil, err
	}
	return api.SetGlobalToolModel204Response{}, nil
}
