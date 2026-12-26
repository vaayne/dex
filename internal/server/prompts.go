package server

import (
	"context"

	"github.com/vaayne/dex/internal/api"
)

func (h *handler) ListPrompts(ctx context.Context, _ api.ListPromptsRequestObject) (api.ListPromptsResponseObject, error) {
	list, err := h.Prompts.List(ctx)
	return api.ListPrompts200JSONResponse(list), err
}

func (h *handler) GetPrompt(ctx context.Context, r api.GetPromptRequestObject) (api.GetPromptResponseObject, error) {
	row, err := h.Prompts.Get(ctx, r.PromptId)
	return api.GetPrompt200JSONResponse(row), err
}

func (h *handler) CreatePrompt(ctx context.Context, r api.CreatePromptRequestObject) (api.CreatePromptResponseObject, error) {
	if r.Body == nil {
		return nil, errInvalid
	}
	row, err := h.Prompts.Create(ctx, *r.Body)
	return api.CreatePrompt201JSONResponse(row), err
}

func (h *handler) UpdatePrompt(ctx context.Context, r api.UpdatePromptRequestObject) (api.UpdatePromptResponseObject, error) {
	if r.Body == nil {
		return nil, errInvalid
	}
	input := api.PromptInput{Name: r.Body.Name, Body: r.Body.Body}
	row, err := h.Prompts.UpdateIfCurrent(ctx, r.PromptId, input, r.Body.Expected)
	return api.UpdatePrompt200JSONResponse(row), err
}

func (h *handler) DeletePrompt(ctx context.Context, r api.DeletePromptRequestObject) (api.DeletePromptResponseObject, error) {
	return api.DeletePrompt204Response{}, h.Prompts.Delete(ctx, r.PromptId)
}
