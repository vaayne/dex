package server

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/settings"
)

// convert converts the strings of pi-ai enums to their API types.
func convert[T ~string, S ~string](values []S) []T {
	out := make([]T, len(values))
	for i, v := range values {
		out[i] = T(v)
	}
	return out
}

func (h *handler) ListModels(ctx context.Context, req api.ListModelsRequestObject) (api.ListModelsResponseObject, error) {
	models, err := h.Settings.ModelChoices(ctx, deref(req.Params.ExcludeProvider))
	if err != nil {
		return nil, err
	}
	out := api.ListModels200JSONResponse{Models: make([]api.Model, len(models))}
	for i, m := range models {
		item := api.Model{
			Provider: m.Provider, Id: m.ID, Name: m.Name, Reasoning: m.Reasoning,
			Input: convert[api.ModelInput](m.Input), ThinkingLevels: convert[api.ThinkingLevel](m.ThinkingLevels),
		}
		if m.Runtime != "" {
			item.GroupRuntime, item.GroupMembers = new(m.Runtime), new(m.Members)
		}
		if m.ContextWindow > 0 {
			item.ContextWindow = new(m.ContextWindow)
		}
		if m.MaxOutputTokens > 0 {
			item.MaxOutputTokens = new(m.MaxOutputTokens)
		}
		out.Models[i] = item
	}
	return out, nil
}

func (h *handler) ListProviderModels(ctx context.Context, req api.ListProviderModelsRequestObject) (api.ListProviderModelsResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	b := req.Body
	models, err := h.Settings.ListProviderModels(ctx, settings.Provider{
		ID: deref(b.ProviderId), DirectoryID: deref(b.DirectoryId), API: b.Api, BaseURL: strings.TrimSpace(deref(b.BaseUrl)),
		APIKey: strings.TrimSpace(deref(b.ApiKey)), Command: deref(b.Command), Args: deref(b.Args), RunnerID: deref(b.RunnerId),
	})
	if err != nil {
		return nil, err
	}
	return providerModelsView(b.Api, models), nil
}

func providerModelsView(protocol string, models []engine.ListedModel) api.ListProviderModels200JSONResponse {
	out := api.ListProviderModels200JSONResponse{Models: make([]api.ProviderModel, len(models))}
	for i, m := range models {
		item := api.ProviderModel{Id: m.ID, Name: m.Name}
		if !engine.IsCLIAPI(protocol) && m.ContextWindow > 0 {
			input := []api.ModelInput{api.Text}
			if m.SupportsImages {
				input = append(input, api.Image)
			}
			item.ContextWindow = new(m.ContextWindow)
			item.MaxOutputTokens = new(m.MaxOutputTokens)
			item.Reasoning = new(m.Reasoning)
			item.Input = &input
			item.Matched = new(m.Matched)
		}
		out.Models[i] = item
	}
	return out
}

func (h *handler) SearchModelTemplates(_ context.Context, req api.SearchModelTemplatesRequestObject) (api.SearchModelTemplatesResponseObject, error) {
	q := strings.TrimSpace(deref(req.Params.Q))
	limit := 30
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	if utf8.RuneCountInString(q) > 200 || limit < 1 || limit > 30 {
		return nil, errInvalid
	}
	templates := h.Settings.SearchModelTemplates(q, limit)
	out := api.SearchModelTemplates200JSONResponse{Models: make([]api.ModelTemplate, len(templates))}
	for i, tpl := range templates {
		out.Models[i] = api.ModelTemplate{
			Id:              tpl.ID,
			Name:            tpl.Name,
			Source:          api.ModelTemplateSource(tpl.Source),
			ContextWindow:   tpl.ContextWindow,
			MaxOutputTokens: tpl.MaxOutputTokens,
			Reasoning:       tpl.Reasoning,
			Input:           convert[api.ModelInput](tpl.Input),
		}
	}
	return out, nil
}
