package server

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"strings"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/recally-io/dex/internal/acpproc"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/notify"
	"github.com/recally-io/dex/internal/settings"
)

func (h *handler) GetSettings(ctx context.Context, _ api.GetSettingsRequestObject) (api.GetSettingsResponseObject, error) {
	s, err := h.Settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	out := api.GetSettings200JSONResponse{
		Providers:     make([]api.Provider, len(s.Providers)),
		Builtins:      make([]api.ProviderInfo, len(s.Builtins)),
		Apis:          s.APIs,
		LocalClis:     localCLIViews(s.LocalCLIs),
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

func localCLIViews(clis []acpproc.CLI) []api.LocalCLI {
	out := make([]api.LocalCLI, len(clis))
	for i, cli := range clis {
		out[i] = api.LocalCLI{Id: cli.ID, Name: cli.Name, Command: cli.Command, Args: optional(cli.Args), Path: optional(cli.Path), Detected: cli.Detected}
	}
	return out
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

func (h *handler) GetOnePassword(ctx context.Context, _ api.GetOnePasswordRequestObject) (api.GetOnePasswordResponseObject, error) {
	o, err := h.Settings.OnePassword(ctx)
	return api.GetOnePassword200JSONResponse(onePasswordView(o)), err
}

func (h *handler) SetOnePassword(ctx context.Context, req api.SetOnePasswordRequestObject) (api.SetOnePasswordResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	b := req.Body
	o, err := h.Settings.SetOnePassword(ctx, settings.OnePasswordInput{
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
		Id: p.ID, Name: p.Name, Api: p.API, BaseUrl: p.BaseURL, KeySet: p.KeySet, Models: p.Models,
		Command: optional(p.Command), Args: optional(p.Args), RunnerId: optional(p.RunnerID), ModelCount: &p.ModelCount, Error: optional(p.Error),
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
	if engine.IsCLIAPI(p.API) {
		out.AutoApprove = new(p.AutoApprove)
		out.AcpCanSteer = new(p.ACPCanSteer)
		if len(p.ACPModes) != 0 {
			out.AcpModes = &p.ACPModes
		}
		if len(p.ACPCommands) != 0 {
			out.AcpCommands = &p.ACPCommands
		}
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
	p, err := h.Settings.SetProvider(ctx, settings.Provider{
		ID: req.ProviderId, API: b.Api, Name: deref(b.Name), BaseURL: strings.TrimSpace(deref(b.BaseUrl)),
		APIKey: strings.TrimSpace(deref(b.ApiKey)), Command: deref(b.Command), Args: deref(b.Args),
		AutoApprove: b.AutoApprove != nil && *b.AutoApprove, RunnerID: deref(b.RunnerId),
		Models: derefSlice(b.Models), ModelConfigs: modelConfigs,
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
	quota, err := h.Settings.ProviderQuota(ctx, req.ProviderId)
	if err != nil {
		return nil, err
	}
	return api.GetProviderQuota200JSONResponse(quota), nil
}

func (h *handler) GetProviderUpdate(ctx context.Context, req api.GetProviderUpdateRequestObject) (api.GetProviderUpdateResponseObject, error) {
	update, err := h.Settings.ProviderUpdate(ctx, req.ProviderId)
	if err != nil {
		return nil, err
	}
	return api.GetProviderUpdate200JSONResponse(update), nil
}

func (h *handler) UpdateProvider(ctx context.Context, req api.UpdateProviderRequestObject) (api.UpdateProviderResponseObject, error) {
	update, err := h.Settings.UpdateProvider(ctx, req.ProviderId)
	if err != nil {
		return nil, err
	}
	return api.UpdateProvider200JSONResponse(update), nil
}

func (h *handler) DeleteProvider(ctx context.Context, req api.DeleteProviderRequestObject) (api.DeleteProviderResponseObject, error) {
	if err := h.Settings.DeleteProvider(ctx, req.ProviderId); err != nil {
		return nil, err
	}
	return api.DeleteProvider200JSONResponse(ok), nil
}
