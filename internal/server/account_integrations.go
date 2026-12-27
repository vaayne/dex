package server

import (
	"context"
	"net/http"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/engine"
)

type integrationEngineKey struct{}
type integrationBotKey struct{}

func (h *handler) integrationEngine(ctx context.Context) *engine.Bots {
	if scoped, ok := ctx.Value(integrationEngineKey{}).(*engine.Bots); ok {
		return scoped
	}
	return h.Engine
}

// withAccountIntegrations binds the existing Skill handlers to the caller's engine.
// Vault handlers keep authorization and the encrypted write in the same transaction.
func (h *handler) withAccountIntegrations(next api.StrictHandlerFunc, operation string) api.StrictHandlerFunc {
	checkedWriter := false
	switch operation {
	case "GetSharedIntegrations", "GetBotIntegrations",
		"CreateSharedSkill", "GetSharedSkill", "UpdateSharedSkill", "DeleteSharedSkill",
		"CreateBotSkill", "GetBotSkill", "UpdateBotSkill", "DeleteBotSkill":
		checkedWriter = true
	case "ReloadBotIntegrations",
		"CreateSharedMcpServer", "GetSharedMcpServer", "UpdateSharedMcpServer", "DeleteSharedMcpServer", "SetSharedMcpServerEnabled", "StartSharedMcpOAuth",
		"CreateMcpServer", "GetBotMcpServer", "UpdateBotMcpServer", "DeleteBotMcpServer", "SetBotMcpServerEnabled", "StartMcpOAuth":
	default:
		return next
	}
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, request any) (response any, err error) {
		chat, err := h.AccountChat(accountID(ctx))
		if err != nil {
			return nil, err
		}
		err = chat.WithIntegrations(ctx, r.PathValue("botId"), checkedWriter && r.Method != http.MethodGet, func(bots *engine.Bots, runtime string) error {
			ctx = context.WithValue(ctx, integrationEngineKey{}, bots)
			ctx = context.WithValue(ctx, botKey{}, runtime)
			ctx = context.WithValue(ctx, integrationBotKey{}, r.PathValue("botId"))
			var runErr error
			response, runErr = next(ctx, w, r, request)
			return runErr
		})
		return response, err
	}
}

func (h *accountHandler) ListVault(ctx context.Context, req api.ListVaultRequestObject) (api.ListVaultResponseObject, error) {
	chat, err := h.AccountChat(accountID(ctx))
	if err != nil {
		return nil, err
	}
	list, err := chat.ListIntegrationVault(ctx, req.BotId, h.AccountVault)
	return vaultMetadataResponse(list), err
}

func (h *accountHandler) PutVault(ctx context.Context, req api.PutVaultRequestObject) (api.PutVaultResponseObject, error) {
	if req.Body == nil || req.Body.Value == nil {
		return nil, errInvalid
	}
	chat, err := h.AccountChat(accountID(ctx))
	if err != nil {
		return nil, err
	}
	err = chat.EditIntegrationVault(ctx, req.BotId, string(req.Body.Scope), req.Body.Name, req.Body.Value, h.AccountVault)
	return api.PutVault200JSONResponse(ok), err
}

func (h *accountHandler) DeleteVault(ctx context.Context, req api.DeleteVaultRequestObject) (api.DeleteVaultResponseObject, error) {
	chat, err := h.AccountChat(accountID(ctx))
	if err != nil {
		return nil, err
	}
	err = chat.EditIntegrationVault(ctx, req.BotId, string(req.Params.Scope), req.Params.Name, nil, h.AccountVault)
	return api.DeleteVault200JSONResponse(ok), err
}
