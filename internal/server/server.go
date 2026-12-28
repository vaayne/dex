// Package server serves the HTTP API of api/openapi.yaml.
package server

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/automation"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/channel/feishu"
	"github.com/vaayne/dex/internal/channel/pairing"
	"github.com/vaayne/dex/internal/channel/telegram"
	"github.com/vaayne/dex/internal/channel/wechat"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/event"
	"github.com/vaayne/dex/internal/host/sysops"
	"github.com/vaayne/dex/internal/live"
	"github.com/vaayne/dex/internal/pluginhost"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/settings"
	tasksvc "github.com/vaayne/dex/internal/task"
	"github.com/vaayne/dex/internal/upload"
	"github.com/vaayne/dex/internal/vault"
	"github.com/vaayne/dex/internal/vmbudget"
)

// Config holds what the handler serves.
type Config struct {
	AccountChat              func(string) (*account.Chat, error)
	AccountDB                *sql.DB
	AccountProviderTransport http.RoundTripper
	AccountVault             *vault.Store
	Sessions                 *session.Service
	Automations              *automation.Service
	Events                   *event.Service
	Tasks                    *tasksvc.Service
	Changes                  *change.Broker
	Settings                 *settings.Service
	Bots                     *bot.Service
	Pairing                  *pairing.Service
	BindMCPFlowCancellation  func(func(string))
	Telegram                 *telegram.SetupService
	Feishu                   *feishu.SetupService
	Wechat                   *wechat.SetupService
	Artifacts                *artifact.Service
	Live                     *live.Hub
	DataDir                  string
	SSHHome                  string
	Version                  string
	ReleaseBase              string

	// Catalog origin overrides for local upstreams in tests.
	SkillCatalogURL string
	McpRegistryURL  string
	// Engine owns native execution and extensions.
	Engine *engine.Bots
	// CLIMCP serves CLI turn grants outside the generated owner API.
	CLIMCP *engine.CLIMCP
	Envs   *runner.Manager
	// RunnerChanged requests a reload after a saved environment change.
	RunnerChanged func(context.Context, string)
	// Runners enrolls remote machines and serves their sessions.
	Runners *runner.Runners
	// System owns server upgrades, restarts, backups, and recent logs.
	System *sysops.Manager

	PluginHost *pluginhost.Service

	// WebHandler serves the web UI at /. If nil, no web UI is served.
	WebHandler http.Handler

	// ChannelWebhooks authenticates provider callbacks independently of the admin token.
	ChannelWebhooks http.Handler

	// Token is the access token that the API requires, or empty for no authentication.
	Token string
}

// errInvalid is a request that the handler refuses with 400.
var errInvalid = errors.New("invalid request")

// New returns the handler for the API under /api/ and the optional web UI at /. The API requires
// cfg.Token when it is set. It refuses cross-site writes, so a web page in the user's browser
// cannot send messages or change settings, and cannot sign in.
func New(cfg Config) http.Handler {
	return NewWithContext(context.Background(), cfg)
}

// NewWithContext uses the application lifetime during listener startup.
func NewWithContext(ctx context.Context, cfg Config) http.Handler {
	if cfg.Changes == nil {
		cfg.Changes = new(change.Broker)
	}
	if cfg.Settings == nil && cfg.AccountDB != nil {
		cfg.Settings = settings.New(cfg.AccountDB, nil, nil, nil)
	}
	if cfg.Tasks == nil && cfg.AccountDB != nil {
		cfg.Tasks = tasksvc.New(cfg.AccountDB, nil)
		cfg.Tasks.SetDeliveryAuthorization(func(context.Context, *sqlc.Queries, sqlc.Session) (string, error) {
			return "", account.ErrDenied
		})
	}
	mux := http.NewServeMux()
	h := &handler{Config: cfg, Service: cfg.PluginHost, startedAt: time.Now().UnixMilli()}
	if cfg.BindMCPFlowCancellation != nil {
		cfg.BindMCPFlowCancellation(h.mcpOAuth.cancelBot)
	}
	var endpoints api.StrictServerInterface = h
	var strictMiddleware []api.StrictMiddlewareFunc
	if cfg.AccountDB != nil {
		endpoints = &accountHandler{handler: h}
		strictMiddleware = append(strictMiddleware, h.withAccountIntegrations)
	}
	strict := api.NewStrictHandlerWithOptions(endpoints, strictMiddleware, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return
			}
			if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
				writeError(w, http.StatusRequestEntityTooLarge, "request body is too large")
				return
			}
			// Decoder errors can quote a value with the wrong JSON type.
			if r.URL.Path == "/api/session" || r.URL.Path == "/api/claim" || r.URL.Path == "/api/recover" ||
				strings.HasPrefix(r.URL.Path, "/api/settings/plugins") || strings.HasPrefix(r.URL.Path, "/api/settings/events") || strings.HasSuffix(r.URL.Path, "/vault") || strings.HasSuffix(r.URL.Path, "/oauth") || strings.Contains(r.URL.Path, "/integrations/mcp") {
				writeError(w, http.StatusBadRequest, "the request is not valid")
				return
			}
			writeError(w, http.StatusBadRequest, "the request is not valid: "+err.Error())
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return
			}
			status := http.StatusInternalServerError
			switch {
			case errors.Is(err, runner.ErrRunnerDenied):
				status = http.StatusForbidden
			case errors.Is(err, runner.ErrDockerConflict):
				status = http.StatusConflict
			case errors.Is(err, runner.ErrDockerUnavailable):
				status = http.StatusServiceUnavailable
			case strings.HasPrefix(r.URL.Path, "/api/settings/docker-runners") && errors.Is(err, runner.ErrInvalidConfig):
				status = http.StatusBadRequest
			case errors.Is(err, settings.ErrInvalid), errors.Is(err, bot.ErrInvalid), errors.Is(err, pairing.ErrNotificationTargetUnavailable), errors.Is(err, telegram.ErrInvalid), errors.Is(err, feishu.ErrInvalid), errors.Is(err, wechat.ErrInvalid), errors.Is(err, errInvalid), errors.Is(err, automation.ErrInvalid), errors.Is(err, sysops.ErrInvalid),
				errors.Is(err, artifact.ErrInvalidName), errors.Is(err, upload.ErrInvalidName), errors.Is(err, session.ErrQuestionInvalid), errors.Is(err, engine.ErrInvalidInput), errors.Is(err, runner.ErrInvalidConfig), errors.Is(err, session.ErrRejected), errors.Is(err, session.ErrProjectInvalid), errors.Is(err, session.ErrRunnerInvalid), errors.Is(err, runner.ErrNotFound), errors.Is(err, runner.ErrAmbiguous):
				status = http.StatusBadRequest
			case errors.Is(err, pluginhost.ErrInvalid):
				status = http.StatusBadRequest
			case errors.Is(err, pluginhost.ErrConflict), errors.Is(err, runner.ErrRunnerQuarantined), errors.Is(err, runner.ErrRunnerInUse), errors.Is(err, runner.ErrRunnerConflict):
				status = http.StatusConflict
			case errors.Is(err, pluginhost.ErrUnavailable), errors.Is(err, vmbudget.ErrFull), cfg.AccountDB != nil && errors.Is(err, runner.ErrUnavailable):
				status = http.StatusServiceUnavailable
			case errors.Is(err, session.ErrProcessStateUnknown), errors.Is(err, sysops.ErrBusy), errors.Is(err, sysops.ErrUnsupported), errors.Is(err, tasksvc.ErrConflict):
				status = http.StatusConflict
			case errors.Is(err, tasksvc.ErrRevision):
				status = http.StatusPreconditionFailed
			case errors.Is(err, upload.ErrTooLarge), errors.Is(err, bot.ErrAvatarTooLarge):
				status = http.StatusRequestEntityTooLarge
			case errors.Is(err, engine.ErrModelsPending):
				status = http.StatusServiceUnavailable
			case errors.Is(err, account.ErrDenied), errors.Is(err, session.ErrCLIAction), errors.Is(err, tasksvc.ErrForbidden):
				status = http.StatusForbidden
			case errors.Is(err, runner.ErrRunnerCredential), os.IsNotExist(err), errors.Is(err, os.ErrNotExist), errors.Is(err, sql.ErrNoRows), errors.Is(err, bot.ErrNotFound), errors.Is(err, settings.ErrNotFound), errors.Is(err, session.ErrNotFound), errors.Is(err, automation.ErrNotFound), errors.Is(err, upload.ErrNotFound), errors.Is(err, artifact.ErrNotFound), errors.Is(err, db.ErrBotMissing), errors.Is(err, engine.ErrItemNotFound), errors.Is(err, engine.ErrNoCLIProvider):
				status = http.StatusNotFound
			case errors.Is(err, settings.ErrConflict), errors.Is(err, telegram.ErrCredentialInUse), errors.Is(err, feishu.ErrCredentialInUse), errors.Is(err, wechat.ErrCredentialInUse), errors.Is(err, session.ErrMessageID), errors.Is(err, session.ErrResetID), errors.Is(err, session.ErrOperationID), errors.Is(err, session.ErrNoModel), errors.Is(err, session.ErrMaintenanceBusy), errors.Is(err, session.ErrSessionBusy), errors.Is(err, session.ErrAlreadyStarted), errors.Is(err, session.ErrQuestionClosed), errors.Is(err, session.ErrTaskConflict), errors.Is(err, session.ErrRunnerLocked), errors.Is(err, engine.ErrSandboxLoss), errors.Is(err, bot.ErrRunnerBusy), errors.Is(err, session.ErrNothingToContinue), errors.Is(err, session.ErrNothingToCompact), errors.Is(err, session.ErrCLICompact), errors.Is(err, engine.ErrBusy), errors.Is(err, engine.ErrRunnerResetting), errors.Is(err, engine.ErrMaintenance), errors.Is(err, engine.ErrStaleRunTarget), errors.Is(err, engine.ErrMCPServerExists), errors.Is(err, engine.ErrSkillExists), errors.Is(err, engine.ErrDexOARNoActiveSession), errors.Is(err, engine.ErrDexOARUnsupportedControl):
				status = http.StatusConflict
			default:
				slog.Error("api", "err", err)
			}
			// A stream or download can fail after its status and body have started.
			if !w.(*responseWriter).started { //nolint:forcetypeassert // limited wraps every API response.
				writeError(w, status, err.Error())
			}
		},
	})
	if cfg.AccountDB != nil {
		h.mountAccountRoutes(mux, strict)
		return h.accountRoutes(mux)
	}
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{BaseRouter: mux, Middlewares: []api.MiddlewareFunc{h.withBot}})
	if cfg.CLIMCP != nil {
		mux.Handle(engine.CLIMCPPath, cfg.CLIMCP)
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	// A machine reads these paths before it has a token, and it authenticates with its own
	// token afterwards, so they sit outside the admin API.
	h.machineRoutes(mux, false)
	if h.Runners != nil {
		if _, err := h.Runners.StartTailcat(ctx, h.tunnelRoutes(), false); err != nil {
			slog.Warn("Tailcat listener unavailable; check control storage and DERP")
		}
	}
	mux.HandleFunc("GET "+pairing.ChannelApprovalPath+"{id}", h.channelApproval)
	mux.HandleFunc("POST "+pairing.ChannelApprovalPath+"{id}", h.channelApproval)
	mux.HandleFunc("GET /install-machine.sh", h.machineFile)
	mux.HandleFunc("GET "+mcpStartPath, h.beginNativeMcpOAuth)
	mux.HandleFunc("GET "+mcpCallbackPath, h.finishMcpOAuth)
	mux.HandleFunc("GET /machine-release/{file}", h.machineRelease)
	if cfg.ChannelWebhooks != nil {
		mux.Handle("POST /hooks/channels/{platform}/{botId}", http.MaxBytesHandler(cfg.ChannelWebhooks, 4<<20))
	}
	mux.HandleFunc("POST /hooks/events/{id}", cfg.PluginHost.ServeWebhook)
	mux.HandleFunc("/hooks/", http.NotFound)
	if cfg.WebHandler != nil {
		mux.Handle("/", cfg.WebHandler)
	}
	// The longest message is 32000 characters of up to 4 bytes. An upload has room for its
	// multipart headers.
	small, uploads := http.MaxBytesHandler(mux, 256<<10), http.MaxBytesHandler(mux, upload.MaxSize+64<<10)
	avatarImages := http.MaxBytesHandler(mux, bot.AvatarMaxSize+64<<10)
	packages := http.MaxBytesHandler(mux, pluginhost.PackageRequestLimit)
	limited := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w = &responseWriter{ResponseWriter: w}
		parts := strings.Split(r.URL.Path, "/")
		switch {
		case strings.HasPrefix(r.URL.Path, "/hooks/"):
			// Each hook sets its own body limit.
			mux.ServeHTTP(w, r)
		case cfg.CLIMCP != nil && (r.URL.Path == engine.CLIMCPPath ||
			r.Method == http.MethodPost && len(parts) == 4 && parts[1] == "machine" && parts[3] == "mcp"):
			// The CLI MCP handler uses the same body limit as the stdio bridge.
			mux.ServeHTTP(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/settings/plugins",
			r.Method == http.MethodPut && r.URL.Path == "/api/settings/plugins/source/file":
			packages.ServeHTTP(w, r)
		case len(parts) == 5 && parts[1] == "api" && parts[2] == "bots" && parts[4] == "uploads":
			uploads.ServeHTTP(w, r)
		case r.Method == http.MethodPut && len(parts) == 5 && parts[1] == "api" && parts[2] == "bots" && parts[4] == "avatar-image":
			avatarImages.ServeHTTP(w, r)
		default:
			small.ServeHTTP(w, r)
		}
	})
	origins := http.NewCrossOriginProtection()
	origins.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, pairing.ChannelApprovalPath) {
			auditDeniedChannelApproval()
		}
		http.Error(w, origins.Check(r).Error(), http.StatusForbidden)
	}))
	console := origins.Handler(requireToken(cfg.Token, limited))
	if cfg.Settings != nil && cfg.Settings.Previews != nil {
		return cfg.Settings.Previews.Handler(console, func(r *http.Request) bool { return cfg.Token != "" && authorized(r, cfg.Token) })
	}
	return console
}

type responseWriter struct {
	http.ResponseWriter
	started bool
}

func (w *responseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *responseWriter) WriteHeader(status int) {
	if status >= 200 || status == http.StatusSwitchingProtocols {
		w.started = true
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *responseWriter) Write(body []byte) (int, error) {
	if !w.started {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}

func (w *responseWriter) Flush() {
	_ = w.FlushError()
}

func (w *responseWriter) FlushError() error {
	if !w.started {
		w.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (h *handler) mountAccountRoutes(mux *http.ServeMux, strict api.ServerInterface) {
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{BaseRouter: mux})
	if h.PluginHost != nil {
		mux.HandleFunc("POST /hooks/events/{id}", h.PluginHost.ServeWebhook)
	}
	if h.Pairing != nil {
		mux.HandleFunc("GET "+pairing.ChannelApprovalPath+"{id}", h.channelApproval)
		mux.HandleFunc("POST "+pairing.ChannelApprovalPath+"{id}", h.channelApproval)
	}
	if h.ChannelWebhooks != nil {
		mux.Handle("POST /hooks/channels/{platform}/{botId}", http.MaxBytesHandler(h.ChannelWebhooks, 4<<20))
	}
	mux.HandleFunc("POST "+engine.CLIMCPPath, h.accountCLIMCP)
	mux.HandleFunc("GET "+mcpStartPath, h.beginNativeMcpOAuth)
	mux.HandleFunc("GET "+mcpCallbackPath, h.finishMcpOAuth)
	h.machineRoutes(mux, false)
}

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.MarshalWrite(w, api.Error{Error: message}); err != nil {
		slog.Error("write response", "err", err)
	}
}

type handler struct {
	startedAt int64
	Config
	*pluginhost.Service
	samples         sampleGate
	board           boardReads
	runnerReleaseMu sync.Mutex
	mcpOAuth        mcpOAuthRequests
}

type botKey struct{}

func botID(ctx context.Context) string {
	return ctx.Value(botKey{}).(string) //nolint:forcetypeassert // withBot sets this value on every bot route.
}

// withBot checks the path before the strict handler decodes the body or opens storage.
func (h *handler) withBot(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("botId")
		if r.Pattern == legacyArtifactRoute {
			// The Bot ID only keys the lookup, so the link works after the Bot is deleted.
			next.ServeHTTP(w, r)
			return
		}
		if id != "" {
			_, err := h.Bots.Bot(r.Context(), id)
			if err != nil {
				if r.Context().Err() != nil {
					return
				}
				status := http.StatusInternalServerError
				if errors.Is(err, bot.ErrNotFound) {
					status = http.StatusNotFound
				} else {
					slog.Error("read request bot", "err", err)
				}
				writeError(w, status, err.Error())
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), botKey{}, id))
		}
		if (id != "" && strings.HasSuffix(r.URL.Path, "/oauth")) || r.Pattern == "PUT /api/settings/preview" || r.Pattern == "POST /api/integrations/mcp/{name}/oauth" {
			w.Header().Set("Cache-Control", "no-store")
			r = r.WithContext(context.WithValue(r.Context(), mcpOAuthRequestKey{}, mcpOAuthOrigin{origin: r.Header.Get("Origin"), host: r.Host}))
		}
		next.ServeHTTP(w, r)
	})
}

const legacyArtifactRoute = "GET /api/bots/{botId}/artifacts/{artifactName}"

var ok = api.Ok{Status: api.OkStatusOk}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
