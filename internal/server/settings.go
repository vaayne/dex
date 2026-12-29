package server

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"

	"github.com/vaayne/dex/harness/ai"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/notify"
	"github.com/vaayne/dex/internal/settings"
)

func (h *handler) GetSettings(ctx context.Context, _ api.GetSettingsRequestObject) (api.GetSettingsResponseObject, error) {
	s, err := h.Settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	out := api.GetSettings200JSONResponse{
		ProviderGroups: s.ProviderGroups,
		Providers:      make([]api.Provider, len(s.Providers)),
		Builtins:       make([]api.ProviderInfo, len(s.Builtins)),
		Directory:      &s.Directory,
		Apis:           s.APIs, Protocols: &s.Protocols,
		ContextWindow: s.ContextWindow,
		QuietHours:    api.QuietHours{Start: s.QuietHours.Start, End: s.QuietHours.End, Timezone: s.QuietHours.Timezone},
	}
	for i, p := range s.Providers {
		out.Providers[i] = providerView(p)
	}
	for i, b := range s.Builtins {
		out.Builtins[i] = api.ProviderInfo{Id: b.ID, Name: b.Name, Source: optional(b.Source)}
	}
	return out, nil
}

func (h *handler) SetProviderGroups(ctx context.Context, req api.SetProviderGroupsRequestObject) (api.SetProviderGroupsResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	if err := h.Settings.SetProviderGroups(ctx, *req.Body); err != nil {
		return nil, err
	}
	return api.SetProviderGroups204Response{}, nil
}

func (h *handler) SetContextWindow(ctx context.Context, req api.SetContextWindowRequestObject) (api.SetContextWindowResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	window, err := parseContextWindow(req.Body.ContextWindow)
	if err != nil {
		return nil, err
	}
	if err := h.Settings.SetContextWindow(ctx, window); err != nil {
		return nil, err
	}
	return api.SetContextWindow204Response{}, nil
}

func parseContextWindow(raw jsontext.Value) (*int, error) {
	var window *int
	if err := json.Unmarshal(raw, &window); err != nil || (window != nil && (*window < 1 || *window > 2147483647)) {
		return nil, fmt.Errorf("%w: context window must be a positive whole number of tokens up to 2147483647, or null", settings.ErrInvalid)
	}
	return window, nil
}

func (h *handler) SetQuietHours(ctx context.Context, req api.SetQuietHoursRequestObject) (api.SetQuietHoursResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	b := *req.Body
	if err := h.Settings.SetQuietHours(ctx, notify.QuietHours{Start: b.Start, End: b.End, Timezone: b.Timezone}); err != nil {
		return nil, err
	}
	return api.SetQuietHours200JSONResponse(*req.Body), nil
}

func (h *accountHandler) GetOnePassword(ctx context.Context, _ api.GetOnePasswordRequestObject) (api.GetOnePasswordResponseObject, error) {
	chat, err := h.AccountChat(accountID(ctx))
	if err != nil {
		return nil, err
	}
	o, err := chat.OnePassword(ctx)
	return api.GetOnePassword200JSONResponse(onePasswordView(o)), err
}

func (h *accountHandler) SetOnePassword(ctx context.Context, req api.SetOnePasswordRequestObject) (api.SetOnePasswordResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	b := req.Body
	chat, err := h.AccountChat(accountID(ctx))
	if err != nil {
		return nil, err
	}
	o, err := chat.SetOnePassword(ctx, settings.OnePasswordInput{
		Mode: string(b.Mode), ConnectHost: deref(b.ConnectHost), ConnectToken: deref(b.ConnectToken), ServiceAccountToken: deref(b.ServiceAccountToken),
	})
	if err != nil {
		return nil, err
	}
	return api.SetOnePassword200JSONResponse(onePasswordView(o)), nil
}

func onePasswordView(o settings.OnePassword) api.OnePassword {
	return api.OnePassword{
		Mode: api.OnePasswordMode(o.Mode), ConnectHost: o.ConnectHost, ConnectTokenSet: o.ConnectTokenSet,
		ServiceAccountTokenSet: o.ServiceAccountTokenSet, Cli: o.CLI,
	}
}

func providerView(p settings.Provider) api.Provider {
	out := api.Provider{
		Generation: optional(p.Generation), ApiMode: optional(p.APIMode), SetupApi: optional(p.SetupAPI), LegacyRoute: optionalBool(p.LegacyRoute != ""),
		DirectoryId: optional(p.DirectoryID), SessionTokenSet: optionalBool(p.SessionTokenSet),
		Id: p.ID, Name: p.Name, Api: p.API, BaseUrl: p.BaseURL, KeySet: p.KeySet, Models: p.Models,
		Command: optional(p.Command), Args: optional(p.Args), RunnerId: optional(p.RunnerID), ModelCount: &p.ModelCount, Error: optional(p.Error),
	}
	if (p.Connection != engine.ProviderConnection{}) {
		out.Connection = &p.Connection
	}
	if p.CLICapabilities != nil {
		out.CliCapabilities = &api.CLICapabilities{
			Compact:       p.CLICapabilities.Compact,
			CompactReason: optional(p.CLICapabilities.CompactReason),
			Steer:         p.CLICapabilities.Steer,
			StopTask:      optionalBool(p.CLICapabilities.StopTask),
			Fork:          optionalBool(p.CLICapabilities.Fork),
		}
	}
	if len(p.ModelConfigs) > 0 {
		cfgs := make(map[string]api.ModelConfig, len(p.ModelConfigs))
		for id, cfg := range p.ModelConfigs {
			cfgs[id] = api.ModelConfig{
				ContextWindow:   cfg.ContextWindow,
				MaxOutputTokens: cfg.MaxOutputTokens,
				Reasoning:       cfg.Reasoning,
				Input:           convert[api.ModelInput](cfg.Input),
			}
		}
		out.ModelConfigs = &cfgs
	}
	return out
}

func (h *handler) SetProvider(ctx context.Context, req api.SetProviderRequestObject) (api.SetProviderResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	b := req.Body
	var modelConfigs map[string]engine.ModelConfig
	if b.ModelConfigs != nil && len(*b.ModelConfigs) > 0 {
		modelConfigs = make(map[string]engine.ModelConfig, len(*b.ModelConfigs))
		for id, cfg := range *b.ModelConfigs {
			modelConfigs[id] = engine.ModelConfig{
				ContextWindow:   cfg.ContextWindow,
				MaxOutputTokens: cfg.MaxOutputTokens,
				Reasoning:       cfg.Reasoning,
				Input:           convert[ai.ModelInputModality](cfg.Input),
			}
		}
	}
	var connection engine.ProviderConnection
	if b.Connection != nil {
		connection = *b.Connection
	}
	p, err := h.Settings.SetProvider(ctx, settings.Provider{
		ID: req.ProviderId, APIMode: deref(b.ApiMode), DirectoryID: deref(b.DirectoryId), Connection: connection, SessionToken: deref(b.SessionToken), API: b.Api, Name: deref(b.Name), BaseURL: deref(b.BaseUrl),
		APIKey: deref(b.ApiKey), Command: deref(b.Command), Args: deref(b.Args),
		RunnerID: deref(b.RunnerId),
		Models:   derefSlice(b.Models), ModelConfigs: modelConfigs,
	})
	if err != nil {
		return nil, err
	}
	return api.SetProvider200JSONResponse(providerView(p)), nil
}

func derefSlice(s *[]string) []string {
	if s == nil {
		return nil
	}
	return *s
}

func (h *handler) GetProviderQuota(ctx context.Context, req api.GetProviderQuotaRequestObject) (api.GetProviderQuotaResponseObject, error) {
	quota, err := h.Settings.ProviderQuota(ctx, req.ProviderId, deref(req.Params.Generation), deref((*string)(req.Params.Mode)))
	if err != nil {
		return nil, err
	}
	return api.GetProviderQuota200JSONResponse(quota), nil
}

func (h *handler) DeleteProvider(ctx context.Context, req api.DeleteProviderRequestObject) (api.DeleteProviderResponseObject, error) {
	if err := h.Settings.DeleteProvider(ctx, req.ProviderId); err != nil {
		return nil, err
	}
	return api.DeleteProvider200JSONResponse(ok), nil
}

func (h *handler) ListPrompts(ctx context.Context, _ api.ListPromptsRequestObject) (api.ListPromptsResponseObject, error) {
	list, err := h.Settings.ListPrompts(ctx, requestUserID(ctx))
	return api.ListPrompts200JSONResponse(list), err
}

func (h *handler) GetPrompt(ctx context.Context, r api.GetPromptRequestObject) (api.GetPromptResponseObject, error) {
	row, err := h.Settings.GetPrompt(ctx, requestUserID(ctx), r.PromptId)
	return api.GetPrompt200JSONResponse(row), err
}

func (h *handler) CreatePrompt(ctx context.Context, r api.CreatePromptRequestObject) (api.CreatePromptResponseObject, error) {
	if r.Body == nil {
		return nil, errInvalid
	}
	row, err := h.Settings.CreatePrompt(ctx, requestUserID(ctx), *r.Body)
	return api.CreatePrompt201JSONResponse(row), err
}

func (h *handler) UpdatePrompt(ctx context.Context, r api.UpdatePromptRequestObject) (api.UpdatePromptResponseObject, error) {
	if r.Body == nil {
		return nil, errInvalid
	}
	row, err := h.Settings.UpdatePrompt(ctx, requestUserID(ctx), r.PromptId, api.PromptInput{Name: r.Body.Name, Body: r.Body.Body}, r.Body.Expected)
	return api.UpdatePrompt200JSONResponse(row), err
}

func (h *handler) DeletePrompt(ctx context.Context, r api.DeletePromptRequestObject) (api.DeletePromptResponseObject, error) {
	return api.DeletePrompt204Response{}, h.Settings.DeletePrompt(ctx, requestUserID(ctx), r.PromptId)
}
