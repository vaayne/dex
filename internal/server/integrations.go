package server

import (
	"context"
	"encoding/json/v2"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/vault"
)

func (h *handler) integrationView(ctx context.Context) (api.BotIntegrations, error) {
	info, err := h.integrationEngine(ctx).Extensions(ctx, botID(ctx))
	if err != nil {
		return api.BotIntegrations{}, err
	}
	var out api.BotIntegrations
	raw, err := json.Marshal(info)
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}

func mcpDetailResponse(d engine.MCPServerDetail) api.McpServerDetail {
	out := api.McpServerDetail{
		Name:      d.Name,
		Scope:     api.IntegrationScope(d.Scope),
		Overrides: d.Overrides,
		HasShared: d.HasShared,
		State:     api.McpServerDetailState(d.State),
		Disabled:  d.Disabled,
		Tools:     d.Tools,
		Error:     optional(d.Error),
		Url:       optional(d.URL),
		Command:   optional(d.Command),
		Cwd:       optional(d.Cwd),
	}
	if out.Tools == nil {
		out.Tools = []string{}
	}
	if d.Transport != "" {
		out.Transport = new(api.McpServerDetailTransport(d.Transport))
	}
	if d.OAuthStatus != "" {
		out.OauthStatus = new(api.McpServerDetailOauthStatus(d.OAuthStatus))
	}
	if len(d.Args) > 0 {
		out.Args = &d.Args
	}
	if len(d.Headers) > 0 {
		out.Headers = &d.Headers
	}
	if len(d.Env) > 0 {
		out.Env = &d.Env
	}
	if d.OAuth != nil {
		oauth := api.McpOAuthDetail{
			ClientId:     optional(d.OAuth.ClientID),
			ClientSecret: optional(d.OAuth.ClientSecret),
			Scope:        optional(d.OAuth.Scope),
		}
		if d.OAuth.TokenEndpointAuthMethod != "" {
			oauth.TokenEndpointAuthMethod = new(api.McpOAuthDetailTokenEndpointAuthMethod(d.OAuth.TokenEndpointAuthMethod))
		}
		out.Oauth = &oauth
	}
	return out
}

func skillDetailResponse(d engine.SkillDetail) api.SkillDetail {
	files := d.Files
	if files == nil {
		files = []string{}
	}
	return api.SkillDetail{
		Name:        d.Name,
		Description: d.Description,
		Scope:       api.SkillScope(d.Scope),
		DirName:     d.DirName,
		Path:        d.Path,
		Overrides:   d.Overrides,
		HasShared:   d.HasShared,
		Editable:    d.Editable,
		Error:       optional(d.Error),
		Files:       files,
		ActiveFile:  d.ActiveFile,
		Content:     d.Content,
		Truncated:   d.Truncated,
	}
}

func (h *handler) GetBotIntegrations(ctx context.Context, _ api.GetBotIntegrationsRequestObject) (api.GetBotIntegrationsResponseObject, error) {
	out, err := h.integrationView(ctx)
	return api.GetBotIntegrations200JSONResponse(out), err
}

func (h *handler) CreateMcpServer(ctx context.Context, req api.CreateMcpServerRequestObject) (api.CreateMcpServerResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	// The body type decodes strictly, so unknown fields never reach this point.
	if err := h.integrationEngine(ctx).CreateMCPServer(ctx, botID(ctx), *req.Body); err != nil {
		return nil, err
	}
	return api.CreateMcpServer201JSONResponse(ok), nil
}

func (h *handler) GetBotMcpServer(ctx context.Context, req api.GetBotMcpServerRequestObject) (api.GetBotMcpServerResponseObject, error) {
	detail, err := h.integrationEngine(ctx).GetBotMCPServer(ctx, botID(ctx), req.Name)
	if err != nil {
		return nil, err
	}
	return api.GetBotMcpServer200JSONResponse(mcpDetailResponse(detail)), nil
}

func (h *handler) UpdateBotMcpServer(ctx context.Context, req api.UpdateBotMcpServerRequestObject) (api.UpdateBotMcpServerResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	detail, err := h.integrationEngine(ctx).UpdateBotMCPServer(ctx, botID(ctx), req.Name, *req.Body)
	if err != nil {
		return nil, err
	}
	return api.UpdateBotMcpServer200JSONResponse(mcpDetailResponse(detail)), nil
}

func (h *handler) SetBotMcpServerEnabled(ctx context.Context, req api.SetBotMcpServerEnabledRequestObject) (api.SetBotMcpServerEnabledResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	detail, err := h.integrationEngine(ctx).SetBotMCPServerEnabled(ctx, botID(ctx), req.Name, req.Body.Enabled)
	if err != nil {
		return nil, err
	}
	return api.SetBotMcpServerEnabled200JSONResponse(mcpDetailResponse(detail)), nil
}

func (h *handler) DeleteBotMcpServer(ctx context.Context, req api.DeleteBotMcpServerRequestObject) (api.DeleteBotMcpServerResponseObject, error) {
	if err := h.integrationEngine(ctx).DeleteBotMCPServer(ctx, botID(ctx), req.Name); err != nil {
		return nil, err
	}
	return api.DeleteBotMcpServer200JSONResponse(ok), nil
}

func (h *handler) GetSharedIntegrations(ctx context.Context, _ api.GetSharedIntegrationsRequestObject) (api.GetSharedIntegrationsResponseObject, error) {
	out, err := h.integrationEngine(ctx).SharedIntegrations(ctx)
	return api.GetSharedIntegrations200JSONResponse(out), err
}

func (h *handler) CreateSharedMcpServer(ctx context.Context, req api.CreateSharedMcpServerRequestObject) (api.CreateSharedMcpServerResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	if err := h.integrationEngine(ctx).CreateSharedMCPServer(ctx, *req.Body); err != nil {
		return nil, err
	}
	return api.CreateSharedMcpServer201JSONResponse(ok), nil
}

func (h *handler) GetSharedMcpServer(ctx context.Context, req api.GetSharedMcpServerRequestObject) (api.GetSharedMcpServerResponseObject, error) {
	detail, err := h.integrationEngine(ctx).GetSharedMCPServer(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	return api.GetSharedMcpServer200JSONResponse(mcpDetailResponse(detail)), nil
}

func (h *handler) UpdateSharedMcpServer(ctx context.Context, req api.UpdateSharedMcpServerRequestObject) (api.UpdateSharedMcpServerResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	detail, err := h.integrationEngine(ctx).UpdateSharedMCPServer(ctx, req.Name, *req.Body)
	if err != nil {
		return nil, err
	}
	return api.UpdateSharedMcpServer200JSONResponse(mcpDetailResponse(detail)), nil
}

func (h *handler) SetSharedMcpServerEnabled(ctx context.Context, req api.SetSharedMcpServerEnabledRequestObject) (api.SetSharedMcpServerEnabledResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	detail, err := h.integrationEngine(ctx).SetSharedMCPServerEnabled(ctx, req.Name, req.Body.Enabled)
	if err != nil {
		return nil, err
	}
	return api.SetSharedMcpServerEnabled200JSONResponse(mcpDetailResponse(detail)), nil
}

func (h *handler) DeleteSharedMcpServer(ctx context.Context, req api.DeleteSharedMcpServerRequestObject) (api.DeleteSharedMcpServerResponseObject, error) {
	if err := h.integrationEngine(ctx).DeleteSharedMCPServer(ctx, req.Name); err != nil {
		return nil, err
	}
	return api.DeleteSharedMcpServer200JSONResponse(ok), nil
}

func (h *handler) CreateSharedSkill(ctx context.Context, req api.CreateSharedSkillRequestObject) (api.CreateSharedSkillResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	detail, err := h.integrationEngine(ctx).CreateSharedSkill(ctx, req.Body.Name, req.Body.Content)
	if err != nil {
		return nil, err
	}
	return api.CreateSharedSkill201JSONResponse(skillDetailResponse(detail)), nil
}

func (h *handler) GetSharedSkill(ctx context.Context, req api.GetSharedSkillRequestObject) (api.GetSharedSkillResponseObject, error) {
	detail, err := h.integrationEngine(ctx).GetSharedSkill(ctx, req.Name, deref(req.Params.File))
	if err != nil {
		return nil, err
	}
	return api.GetSharedSkill200JSONResponse(skillDetailResponse(detail)), nil
}

func (h *handler) UpdateSharedSkill(ctx context.Context, req api.UpdateSharedSkillRequestObject) (api.UpdateSharedSkillResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	detail, err := h.integrationEngine(ctx).UpdateSharedSkill(ctx, req.Name, req.Body.Content)
	if err != nil {
		return nil, err
	}
	return api.UpdateSharedSkill200JSONResponse(skillDetailResponse(detail)), nil
}

func (h *handler) DeleteSharedSkill(ctx context.Context, req api.DeleteSharedSkillRequestObject) (api.DeleteSharedSkillResponseObject, error) {
	if err := h.integrationEngine(ctx).DeleteSharedSkill(ctx, req.Name); err != nil {
		return nil, err
	}
	return api.DeleteSharedSkill200JSONResponse(ok), nil
}

func (h *handler) CreateBotSkill(ctx context.Context, req api.CreateBotSkillRequestObject) (api.CreateBotSkillResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	detail, err := h.integrationEngine(ctx).CreateBotSkill(ctx, botID(ctx), req.Body.Name, req.Body.Content)
	if err != nil {
		return nil, err
	}
	return api.CreateBotSkill201JSONResponse(skillDetailResponse(detail)), nil
}

func (h *handler) GetBotSkill(ctx context.Context, req api.GetBotSkillRequestObject) (api.GetBotSkillResponseObject, error) {
	scope := ""
	if req.Params.Scope != nil {
		scope = string(*req.Params.Scope)
	}
	detail, err := h.integrationEngine(ctx).GetBotSkill(ctx, botID(ctx), req.Name, scope, deref(req.Params.File))
	if err != nil {
		return nil, err
	}
	return api.GetBotSkill200JSONResponse(skillDetailResponse(detail)), nil
}

func (h *handler) UpdateBotSkill(ctx context.Context, req api.UpdateBotSkillRequestObject) (api.UpdateBotSkillResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	detail, err := h.integrationEngine(ctx).UpdateBotSkill(ctx, botID(ctx), req.Name, req.Body.Content)
	if err != nil {
		return nil, err
	}
	return api.UpdateBotSkill200JSONResponse(skillDetailResponse(detail)), nil
}

func (h *handler) DeleteBotSkill(ctx context.Context, req api.DeleteBotSkillRequestObject) (api.DeleteBotSkillResponseObject, error) {
	if err := h.integrationEngine(ctx).DeleteBotSkill(ctx, botID(ctx), req.Name); err != nil {
		return nil, err
	}
	return api.DeleteBotSkill200JSONResponse(ok), nil
}

func (h *handler) ListVault(ctx context.Context, _ api.ListVaultRequestObject) (api.ListVaultResponseObject, error) {
	list, err := h.Engine.VaultList(ctx, botID(ctx))
	if err != nil {
		return nil, err
	}
	return vaultMetadataResponse(list), nil
}

func vaultMetadataResponse(list []vault.Metadata) api.ListVault200JSONResponse {
	out := make(api.ListVault200JSONResponse, 0, len(list))
	for _, entry := range list {
		out = append(out, api.VaultEntry{Name: entry.Name, Scope: api.IntegrationScope(entry.Scope), UpdatedAt: entry.UpdatedAt})
	}
	return out
}

func (h *handler) PutVault(ctx context.Context, req api.PutVaultRequestObject) (api.PutVaultResponseObject, error) {
	if req.Body == nil || req.Body.Value == nil {
		return nil, errInvalid
	}
	err := h.Engine.VaultEdit(ctx, botID(ctx), string(req.Body.Scope), req.Body.Name, req.Body.Value)
	return api.PutVault200JSONResponse(ok), err
}

func (h *handler) DeleteVault(ctx context.Context, req api.DeleteVaultRequestObject) (api.DeleteVaultResponseObject, error) {
	err := h.Engine.VaultEdit(ctx, botID(ctx), string(req.Params.Scope), req.Params.Name, nil)
	return api.DeleteVault200JSONResponse(ok), err
}

func (h *handler) ReloadBotIntegrations(ctx context.Context, _ api.ReloadBotIntegrationsRequestObject) (api.ReloadBotIntegrationsResponseObject, error) {
	var err error
	if scoped, ok := ctx.Value(integrationEngineKey{}).(*engine.Bots); ok {
		err = scoped.Reload(ctx, botID(ctx))
	} else {
		err = h.Sessions.ReloadExtensions(ctx, botID(ctx))
	}
	if err != nil {
		return nil, err
	}
	out, err := h.integrationView(ctx)
	return api.ReloadBotIntegrations200JSONResponse(out), err
}
