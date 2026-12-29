package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/channel/pairing"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/pluginhost"
	"github.com/vaayne/dex/internal/upload"
)

type streamCheckKey struct{}
type accountTokenKey struct{}

// Only explicitly scoped routes can reach the API in account mode.
func (h *handler) accountRoutes(mux *http.ServeMux) http.Handler {
	small := http.MaxBytesHandler(mux, 256<<10)
	// Bot instructions hold up to 3 merged 32000-character sections plus separators and JSON overhead.
	botSettings := http.MaxBytesHandler(mux, 1<<20)
	uploads := http.MaxBytesHandler(mux, upload.MaxSize+64<<10)
	avatars := http.MaxBytesHandler(mux, bot.AvatarMaxSize+64<<10)
	integrationRequests := http.MaxBytesHandler(mux, 2<<20)
	pluginPackages := http.MaxBytesHandler(mux, 8<<20)
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path != path.Clean(r.URL.Path) || r.URL.RawPath != "" {
			writeError(w, http.StatusForbidden, "invalid account path")
			return
		}
		_, pattern := mux.Handler(r)
		limited := small
		admin := false
		switch pattern {
		case "GET /hooks/":
			writeError(w, http.StatusForbidden, "unsupported webhook path")
			return
		case "", "GET /api/", "POST /api/", "PUT /api/", "PATCH /api/", "DELETE /api/":
			mux.ServeHTTP(w, r)
			return
		case "POST /api/claim":
			if _, err := r.Cookie(sessionCookie); err == nil || r.Header.Get("Authorization") != "" {
				writeError(w, http.StatusForbidden, "use a signed-out browser to claim an account")
				return
			}
			fallthrough
		case "POST /api/session", "POST /api/recover":
			limited.ServeHTTP(&responseWriter{ResponseWriter: w}, r)
			return
		case "DELETE /api/session":
			if cookie, err := r.Cookie(sessionCookie); err == nil {
				r = r.WithContext(context.WithValue(r.Context(), accountTokenKey{}, cookie.Value))
			}
			limited.ServeHTTP(&responseWriter{ResponseWriter: w}, r)
			return
		case "POST /api/session/recovery-code", "GET /api/tasks", "POST /api/tasks", "GET /api/tasks/{taskKey}", "PATCH /api/tasks/{taskKey}", "POST /api/tasks/{taskKey}/entries":
		case "GET /api/settings/prompts", "POST /api/settings/prompts", "GET /api/settings/prompts/{promptId}", "PUT /api/settings/prompts/{promptId}", "DELETE /api/settings/prompts/{promptId}":
		case "POST /machine/{id}/pair", "GET /machine/{id}/connect", "GET /machine/{id}/release/{file}", "POST /machine/{id}/mcp":
			mux.ServeHTTP(w, r)
			return
		case "GET /api/bots/{botId}/channels", "GET /api/bots/{botId}/channels/feishu", "GET /api/bots/{botId}/notification-targets",
			"PUT /api/bots/{botId}/notification-targets":
			if h.Pairing == nil || h.Feishu == nil {
				writeError(w, http.StatusForbidden, "channels unavailable")
				return
			}
		case "GET " + pairing.ChannelApprovalPath + "{id}", "POST " + pairing.ChannelApprovalPath + "{id}":
		case "POST /hooks/channels/{platform}/{botId}":
			mux.ServeHTTP(w, r)
			return
		case "PUT /api/bots/{botId}/channels/telegram", "DELETE /api/bots/{botId}/channels/telegram",
			"POST /api/bots/{botId}/channels/telegram/pairing",
			"PUT /api/bots/{botId}/channels/feishu", "DELETE /api/bots/{botId}/channels/feishu",
			"POST /api/bots/{botId}/channels/feishu/registration", "POST /api/bots/{botId}/channels/feishu/registration/poll",
			"POST /api/bots/{botId}/channels/wechat/login", "POST /api/bots/{botId}/channels/wechat/login/{loginId}/poll",
			"DELETE /api/bots/{botId}/channels/wechat":
			if h.Telegram == nil || h.Wechat == nil || h.Feishu == nil {
				writeError(w, http.StatusForbidden, "channels unavailable")
				return
			}
		case "PUT /api/telegram/manager",
			"POST /api/bots/{botId}/channels/telegram/managed",
			"GET /api/bots/{botId}/channels/telegram/managed/{setupId}",
			"DELETE /api/bots/{botId}/channels/telegram/managed/{setupId}":
			admin = true
		case "GET /api/system/status", "GET /api/settings/runners/ssh-config", "POST /api/system/backup":
			admin = true
		case "GET /api/bots/{botId}/runners", "GET /api/directories", "GET /api/bots/{botId}/projects":
			if h.Runners == nil {
				writeError(w, http.StatusServiceUnavailable, "personal runners unavailable")
				return
			}
		case "PUT /api/bots/{botId}/sessions/{sessionId}/runner", "PUT /api/bots/{botId}/sessions/{sessionId}/project", "POST /api/bots/{botId}/runner/reset":
			if h.Runners == nil || h.AccountChat == nil {
				writeError(w, http.StatusServiceUnavailable, "personal runners unavailable")
				return
			}
		case "GET /api/tasks/{taskKey}/ephemeral-runner",
			"DELETE /api/tasks/{taskKey}/ephemeral-runner",
			"DELETE /api/tasks/{taskKey}/ephemeral-runner/collaborators/{botId}":
			admin = true
		case "GET /api/settings/docker-runners/hosts", "PUT /api/settings/docker-runners/hosts/{runnerId}",
			"GET /api/settings/docker-runners", "POST /api/settings/docker-runners",
			"GET /api/settings/docker-runners/{runnerId}", "DELETE /api/settings/docker-runners/{runnerId}",
			"POST /api/settings/docker-runners/{runnerId}/start", "POST /api/settings/docker-runners/{runnerId}/stop":
			admin = true
		case "POST /api/maintenance", "DELETE /api/maintenance",
			"PUT /api/system/settings", "POST /api/system/check-update", "POST /api/system/upgrade",
			"POST /api/system/restart", "POST /api/system/cancel", "GET /api/system/logs":
			admin = true
		case "POST /api/settings/runners/probe":
			admin = true
		case "POST /api/settings/oar-runtimes", "POST /api/settings/oar-setup":
			if h.AccountChat == nil {
				writeError(w, http.StatusServiceUnavailable, "CLI runtimes unavailable")
				return
			}
		case "GET /api/settings/preview", "PUT /api/settings/preview":
			if h.Settings == nil || h.Settings.Previews == nil {
				writeError(w, http.StatusForbidden, previewsDisabled.Error)
				return
			}
			admin = true
		case "GET /api/settings/runners/{runnerId}/resources", "GET /api/settings/runners/{runnerId}/desktop":
		case "DELETE /api/settings/runners/{runnerId}", "POST /api/settings/runners/{runnerId}/test",
			"POST /api/settings/runners/{runnerId}/forget-host-key", "POST /api/settings/runners/{runnerId}/pairing",
			"DELETE /api/settings/runners/{runnerId}/pairing":
			if h.Runners == nil {
				writeError(w, http.StatusServiceUnavailable, "personal runners unavailable")
				return
			}
		case "POST /api/cli/mcp", "GET /", "GET /install-machine.sh", "GET /machine-release/{file}":
			mux.ServeHTTP(w, r)
			return
		case "POST /hooks/events/{id}", "POST /hooks/":
			mux.ServeHTTP(w, r)
			return
		case "GET /api/events/held", "POST /api/events/held/{eventId}/attach", "POST /api/events/held/{eventId}/dismiss",
			"GET /api/settings/events", "POST /api/settings/events", "GET /api/settings/events/{subscriptionId}",
			"PUT /api/settings/events/{subscriptionId}", "DELETE /api/settings/events/{subscriptionId}",
			"POST /api/settings/events/{subscriptionId}/archive", "PUT /api/settings/events/{subscriptionId}/secrets/{secret}",
			"POST /api/settings/events/{subscriptionId}/preview", "GET /api/settings/events/{subscriptionId}/deliveries",
			"GET /api/settings/events/{subscriptionId}/session", "GET /api/settings/events/{subscriptionId}/preferences",
			"PUT /api/settings/events/{subscriptionId}/preferences", "POST /api/settings/events/{subscriptionId}/retry":
			if h.Events == nil || h.PluginHost == nil || h.Sessions == nil {
				writeError(w, http.StatusForbidden, "events unavailable")
				return
			}
		case "GET /api/work/sessions", "POST /api/work/seen":
			if h.Sessions == nil {
				writeError(w, http.StatusServiceUnavailable, "sessions unavailable")
				return
			}
		case "GET /api/board/attention", "GET /api/events/stream":
			if h.Sessions == nil || h.Automations == nil || h.Changes == nil {
				writeError(w, http.StatusForbidden, "board unavailable")
				return
			}
		case "GET /api/bots/{botId}/sessions", "POST /api/bots/{botId}/sessions",
			"GET /api/bots/{botId}/sessions/{sessionId}/items/{itemId}", "GET /api/bots/{botId}/sessions/{sessionId}/context",
			"POST /api/bots/{botId}/sessions/{sessionId}/seen",
			"POST /api/bots/{botId}/sessions/{sessionId}/messages/{messageId}/withdraw",
			"POST /api/bots/{botId}/sessions/{sessionId}/clear", "POST /api/bots/{botId}/sessions/{sessionId}/continue",
			"POST /api/bots/{botId}/sessions/{sessionId}/fork", "POST /api/bots/{botId}/sessions/{sessionId}/compact":
			if h.Sessions == nil || h.AccountChat == nil {
				writeError(w, http.StatusForbidden, "sessions unavailable")
				return
			}
		case "POST /api/automations/preview", "GET /api/automations", "GET /api/automations/results",
			"POST /api/automations/results/{runId}/read", "POST /api/automations/results/{runId}/dismiss",
			"GET /api/bots/{botId}/automations", "POST /api/bots/{botId}/automations", "GET /api/bots/{botId}/automations/targets",
			"GET /api/bots/{botId}/automations/{automationId}", "PUT /api/bots/{botId}/automations/{automationId}",
			"DELETE /api/bots/{botId}/automations/{automationId}", "POST /api/bots/{botId}/automations/{automationId}/run",
			"GET /api/bots/{botId}/automations/{automationId}/runs":
			if h.Automations == nil {
				writeError(w, http.StatusForbidden, "automations unavailable")
				return
			}
		case "GET /api/artifacts", "PATCH /api/artifacts/{artifactId}", "DELETE /api/artifacts/{artifactId}",
			"GET /api/artifacts/{artifactId}/versions", "GET /api/artifacts/{artifactId}/versions/{version}",
			"GET /api/bots/{botId}/artifacts/{artifactName}",
			"GET /api/bots/{botId}/sessions/{sessionId}/monitors", "POST /api/bots/{botId}/sessions/{sessionId}/monitors",
			"GET /api/bots/{botId}/sessions/{sessionId}/monitors/{monitorId}", "PATCH /api/bots/{botId}/sessions/{sessionId}/monitors/{monitorId}", "DELETE /api/bots/{botId}/sessions/{sessionId}/monitors/{monitorId}":
			if h.Sessions == nil || h.AccountChat == nil {
				writeError(w, http.StatusForbidden, "sessions unavailable")
				return
			}
		case "GET " + mcpCallbackPath, "GET " + mcpStartPath:
			mux.ServeHTTP(w, r)
			return
		case "POST /api/integrations/mcp", "GET /api/integrations/mcp/{name}",
			"PUT /api/integrations/mcp/{name}", "DELETE /api/integrations/mcp/{name}",
			"PUT /api/integrations/mcp/{name}/enabled", "POST /api/integrations/mcp/{name}/oauth",
			"POST /api/bots/{botId}/integrations/mcp", "GET /api/bots/{botId}/integrations/mcp/{name}",
			"PUT /api/bots/{botId}/integrations/mcp/{name}", "DELETE /api/bots/{botId}/integrations/mcp/{name}",
			"PUT /api/bots/{botId}/integrations/mcp/{name}/enabled", "POST /api/bots/{botId}/integrations/mcp/{name}/oauth":
			if h.AccountChat == nil {
				writeError(w, http.StatusForbidden, "integrations unavailable")
				return
			}
		case "GET /api/integrations/catalog/skills", "GET /api/integrations/catalog/mcp":
		case "GET /api/integrations", "GET /api/bots/{botId}/integrations",
			"POST /api/integrations/skills", "GET /api/integrations/skills/{name}",
			"PUT /api/integrations/skills/{name}", "DELETE /api/integrations/skills/{name}",
			"POST /api/bots/{botId}/integrations/skills", "GET /api/bots/{botId}/integrations/skills/{name}",
			"PUT /api/bots/{botId}/integrations/skills/{name}", "DELETE /api/bots/{botId}/integrations/skills/{name}",
			"POST /api/bots/{botId}/integrations/reload":
			if h.AccountChat == nil {
				writeError(w, http.StatusForbidden, "integrations unavailable")
				return
			}
			limited = integrationRequests
		case "GET /api/bots/{botId}/vault", "PUT /api/bots/{botId}/vault", "DELETE /api/bots/{botId}/vault":
			if h.AccountChat == nil || h.AccountVault == nil {
				writeError(w, http.StatusForbidden, "Vault unavailable")
				return
			}
		case "PUT /api/bots/{botId}/avatar-image":
			limited = avatars
		case "GET /api/bots/{botId}/avatar-image", "GET /api/settings/model-templates", "POST /api/settings/provider-models",
			"DELETE /api/settings/providers/{providerId}", "GET /api/settings/providers/{providerId}/quota",
			"PUT /api/settings/provider-groups", "PUT /api/settings/context-window", "PUT /api/settings/quiet-hours":
		case "GET /api/settings/plugins", "POST /api/settings/plugins",
			"GET /api/settings/plugins/source/file", "PUT /api/settings/plugins/source/file", "DELETE /api/settings/plugins/source/file",
			"GET /api/settings/plugins/{name}/logs", "DELETE /api/settings/plugins/{name}",
			"PUT /api/settings/plugins/{name}/enabled", "PUT /api/settings/plugins/{name}/tools/scope",
			"PUT /api/settings/plugins/{name}/tools/config", "PUT /api/settings/plugins/{name}/tools/secrets/{secret}",
			"GET /api/bots/{botId}/integrations/plugin-tools", "PUT /api/bots/{botId}/integrations/plugin-tools":
			admin = true
			limited = pluginPackages
			if h.PluginHost == nil {
				writeError(w, http.StatusServiceUnavailable, "plugins unavailable")
				return
			}
		case "GET /api/settings/onepassword", "PUT /api/settings/onepassword":
			admin = true
		case "GET /api/health", "GET /api/settings/sharing", "PUT /api/settings/sharing", "POST /api/bots/{botId}/archive":
		case "PATCH /api/settings/users/{userId}", "GET /api/settings/users", "POST /api/settings/users", "PUT /api/settings/users/grants":
			admin = true
		case "POST /api/bots/{botId}/uploads", "GET /api/bots/{botId}/uploads/{uploadId}", "POST /api/bots/{botId}/sessions/{sessionId}/abort", "GET /api/settings", "GET /api/settings/runners", "POST /api/settings/runners", "PUT /api/settings/runners/{runnerId}", "PUT /api/settings/providers/{providerId}", "POST /api/bots", "PUT /api/bots/{botId}", "GET /api/bots", "GET /api/models", "GET /api/bots/{botId}", "GET /api/bots/{botId}/sessions/main",
			"GET /api/bots/{botId}/sessions/{sessionId}/cli-runtime",
			"POST /api/bots/{botId}/sessions/{sessionId}/cli-tasks/{taskId}/stop",
			"GET /api/bots/{botId}/sessions/{sessionId}", "GET /api/bots/{botId}/sessions/{sessionId}/history",
			"GET /api/bots/{botId}/sessions/{sessionId}/events", "PATCH /api/bots/{botId}/sessions/{sessionId}/settings", "PUT /api/bots/{botId}/sessions/{sessionId}/settings", "POST /api/bots/{botId}/sessions/{sessionId}/messages":
			switch pattern {
			case "POST /api/bots/{botId}/uploads":
				limited = uploads
			case "POST /api/bots", "PUT /api/bots/{botId}":
				limited = botSettings
			}
			if h.AccountChat == nil {
				writeError(w, http.StatusForbidden, "chat unavailable")
				return
			}
		default:
			writeError(w, http.StatusForbidden, "unavailable in account mode")
			return
		}
		token := requestToken(r)
		if token == "" {
			writeError(w, http.StatusUnauthorized, signIn)
			return
		}
		if h.AccountDB == nil {
			writeError(w, http.StatusServiceUnavailable, "account storage unavailable")
			return
		}
		user, err := account.Authenticate(r.Context(), sqlc.New(h.AccountDB), token)
		if errors.Is(err, account.ErrDenied) {
			writeError(w, http.StatusUnauthorized, signIn)
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "cannot verify account")
			return
		}
		if admin && user.Role != "admin" {
			writeError(w, http.StatusForbidden, "admin required")
			return
		}
		identity := requestIdentity{id: user.ID, role: user.Role, defaultBotID: user.DefaultBotID}
		ctx := pluginhost.WithEventUser(context.WithValue(r.Context(), identityKey{}, identity), user.ID)
		if pattern == "POST /api/integrations/mcp/{name}/oauth" || pattern == "POST /api/bots/{botId}/integrations/mcp/{name}/oauth" {
			ctx = context.WithValue(ctx, mcpOAuthRequestKey{}, mcpOAuthOrigin{origin: r.Header.Get("Origin"), host: r.Host, credential: sha256.Sum256([]byte(token))})
		}
		if pattern == "PUT /api/settings/preview" {
			ctx = context.WithValue(ctx, mcpOAuthRequestKey{}, mcpOAuthOrigin{origin: r.Header.Get("Origin"), host: r.Host})
		}
		if pattern == "POST /api/session/recovery-code" {
			ctx = context.WithValue(ctx, accountTokenKey{}, token)
		}
		if pattern == "GET /api/events/stream" || pattern == "GET /api/bots/{botId}/sessions/{sessionId}/events" {
			ctx = context.WithValue(ctx, streamCheckKey{}, func(ctx context.Context) error {
				current, err := account.Authenticate(ctx, sqlc.New(h.AccountDB), token)
				if err != nil {
					return err
				}
				if current.ID != identity.id {
					return account.ErrDenied
				}
				return nil
			})
		}
		if pattern == "PATCH /api/tasks/{taskKey}" && r.Body != nil {
			raw, err := io.ReadAll(io.LimitReader(r.Body, (256<<10)+1))
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid request body")
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
			var fields map[string]any
			if len(raw) <= 256<<10 && json.Unmarshal(raw, &fields) == nil {
				if _, exists := fields["ephemeralRunner"]; exists {
					writeError(w, http.StatusForbidden, "ephemeral Docker Runner cannot be modified on PATCH /api/tasks")
					return
				}
			}
		}
		if pattern == "POST /api/bots/{botId}/uploads" && h.AccountChat != nil {
			chat, err := h.AccountChat(user.ID)
			if err != nil {
				writeError(w, http.StatusForbidden, "chat unavailable")
				return
			}
			if chat != nil {
				bot := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/bots/"), "/uploads")
				if _, err := chat.Uploads(ctx, bot, true); errors.Is(err, sql.ErrNoRows) {
					writeError(w, http.StatusNotFound, "bot not found")
					return
				}
			}
		}
		limited.ServeHTTP(&responseWriter{ResponseWriter: w}, r.WithContext(ctx))
	}))
}

func (h *handler) ListUsers(ctx context.Context, _ api.ListUsersRequestObject) (api.ListUsersResponseObject, error) {
	if user := requester(ctx); user.role != "admin" {
		return api.ListUsers403JSONResponse{}, nil
	}
	q := sqlc.New(h.AccountDB)
	users, err := q.DirectoryUsers(ctx)
	if err != nil {
		return nil, err
	}
	resources, err := q.DirectoryResources(ctx)
	if err != nil {
		return nil, err
	}
	out := api.ListUsers200JSONResponse{Users: []api.AccountUser{}, Resources: []api.SharedResource{}}
	for _, u := range users {
		out.Users = append(out.Users, api.AccountUser{Id: u.ID, Name: u.Name, Role: u.Role, Disabled: u.DisabledAt.Valid})
	}
	for _, r := range resources {
		i := len(out.Resources) - 1
		if i < 0 || out.Resources[i].Id != r.ID || out.Resources[i].Kind != r.Kind {
			out.Resources = append(out.Resources, api.SharedResource{Id: r.ID, Kind: r.Kind, Name: r.Name, OwnerId: r.OwnerID, Users: []string{}})
			i++
		}
		if r.UserID.Valid {
			out.Resources[i].Users = append(out.Resources[i].Users, r.UserID.String)
		}
	}
	return out, nil
}

func (h *handler) CreateUser(ctx context.Context, req api.CreateUserRequestObject) (api.CreateUserResponseObject, error) {
	actor := requester(ctx)
	if actor.role != "admin" || req.Body == nil {
		return api.CreateUser403JSONResponse{}, nil
	}
	code, err := account.Create(ctx, h.AccountDB, actor.id, req.Body.Name, string(req.Body.Role))
	if errors.Is(err, account.ErrDenied) {
		return api.CreateUser403JSONResponse{}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.CreateUser201JSONResponse{ClaimCode: code}, nil
}

func (h *handler) ClaimAccount(ctx context.Context, req api.ClaimAccountRequestObject) (api.ClaimAccountResponseObject, error) {
	if h.AccountDB == nil || req.Body == nil {
		return api.ClaimAccount403JSONResponse{Error: "account claim unavailable"}, nil
	}
	token, err := account.Claim(ctx, h.AccountDB, req.Body.ClaimCode)
	if errors.Is(err, account.ErrDenied) {
		return api.ClaimAccount403JSONResponse{Error: "invalid or expired claim code"}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.ClaimAccount200JSONResponse{Token: token}, nil
}

func (h *handler) CreateRecoveryCode(ctx context.Context, _ api.CreateRecoveryCodeRequestObject) (api.CreateRecoveryCodeResponseObject, error) {
	token, ok := ctx.Value(accountTokenKey{}).(string)
	if !ok {
		return api.CreateRecoveryCode401JSONResponse{Error: signIn}, nil
	}
	code, err := account.CreateRecoveryCode(ctx, h.AccountDB, token)
	if errors.Is(err, account.ErrDenied) {
		return api.CreateRecoveryCode401JSONResponse{Error: signIn}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.CreateRecoveryCode200JSONResponse{RecoveryCode: code}, nil
}

func (h *handler) RecoverAccount(ctx context.Context, req api.RecoverAccountRequestObject) (api.RecoverAccountResponseObject, error) {
	denied := api.RecoverAccount403JSONResponse{Error: "invalid or expired recovery code"}
	if h.AccountDB == nil || req.Body == nil {
		return denied, nil
	}
	token, next, err := account.Recover(ctx, h.AccountDB, req.Body.RecoveryCode)
	if errors.Is(err, account.ErrDenied) {
		return denied, nil
	}
	if err != nil {
		return nil, err
	}
	if h.Runners != nil {
		h.Runners.DisconnectInvalidPersonalSessions(context.WithoutCancel(ctx))
	}
	return api.RecoverAccount200JSONResponse{Token: token, RecoveryCode: next}, nil
}

func (h *handler) SetUserGrant(ctx context.Context, req api.SetUserGrantRequestObject) (api.SetUserGrantResponseObject, error) {
	actor := requester(ctx)
	if actor.role != "admin" || req.Body == nil {
		return api.SetUserGrant403JSONResponse{}, nil
	}
	g := account.Grant{Actor: actor.id, User: req.Body.UserId, Kind: string(req.Body.Kind), ID: req.Body.ResourceId}
	if err := g.Set(ctx, h.AccountDB, req.Body.Allow); errors.Is(err, account.ErrRunnerCleanup) {
		return api.SetUserGrant409JSONResponse{Error: err.Error()}, nil
	} else if errors.Is(err, account.ErrDenied) {
		return api.SetUserGrant403JSONResponse{}, nil
	} else if err != nil {
		return nil, err
	}
	h.Changes.PublishFor(g.User, change.TopicBots, change.TopicSettings, change.TopicSessions, change.TopicBoard)
	return api.SetUserGrant204Response{}, nil
}

func (h *handler) ListOwnedResources(ctx context.Context, _ api.ListOwnedResourcesRequestObject) (api.ListOwnedResourcesResponseObject, error) {
	owner := accountID(ctx)
	if owner == "" {
		return api.ListOwnedResources403JSONResponse{}, nil
	}
	rows, err := sqlc.New(h.AccountDB).OwnedResources(ctx, owner)
	if err != nil {
		return nil, err
	}
	out := api.ListOwnedResources200JSONResponse{Resources: []api.OwnedResource{}}
	for _, r := range rows {
		out.Resources = append(out.Resources, api.OwnedResource{Kind: r.Kind, Id: r.ID, Name: r.Name, Shareable: r.Shareable == 1})
	}
	return out, nil
}

func (h *handler) SetResourceSharing(ctx context.Context, req api.SetResourceSharingRequestObject) (api.SetResourceSharingResponseObject, error) {
	owner := accountID(ctx)
	if owner == "" || req.Body == nil {
		return api.SetResourceSharing403JSONResponse{}, nil
	}
	action := "unshare"
	if req.Body.Shareable {
		action = "share"
	}
	if err := account.ChangeSharing(ctx, h.AccountDB, owner, req.Body.Kind, req.Body.Id, action); err != nil {
		return nil, err
	}
	return api.SetResourceSharing204Response{}, nil
}

func (h *handler) ArchiveBot(ctx context.Context, req api.ArchiveBotRequestObject) (api.ArchiveBotResponseObject, error) {
	owner := accountID(ctx)
	if owner == "" {
		return api.ArchiveBot403JSONResponse{}, nil
	}
	if err := account.ChangeSharing(ctx, h.AccountDB, owner, "bot", req.BotId, "archive"); err != nil {
		return nil, err
	}
	return api.ArchiveBot204Response{}, nil
}

func (h *handler) UpdateAccount(ctx context.Context, req api.UpdateAccountRequestObject) (api.UpdateAccountResponseObject, error) {
	actor := accountID(ctx)
	if actor == "" || req.Body == nil || (req.Body.Role == nil) == (req.Body.Disabled == nil) {
		return api.UpdateAccount403JSONResponse{}, nil
	}
	err := account.Update(ctx, h.AccountDB, actor, req.UserId, stringValue(req.Body.Role), req.Body.Disabled)
	if errors.Is(err, account.ErrDenied) {
		return api.UpdateAccount403JSONResponse{}, nil
	}
	if err != nil {
		return nil, err
	}
	if h.Runners != nil {
		h.Runners.DisconnectInvalidPersonalSessions(context.WithoutCancel(ctx))
	}
	h.Changes.PublishFor(req.UserId, change.TopicSettings)
	return api.UpdateAccount204Response{}, nil
}
