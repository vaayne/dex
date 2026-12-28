// Package app connects business storage, native execution, HTTP, and channels.
package app

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/automation"
	"github.com/vaayne/dex/internal/background"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/channel"
	"github.com/vaayne/dex/internal/channel/feishu"
	"github.com/vaayne/dex/internal/channel/pairing"
	"github.com/vaayne/dex/internal/channel/telegram"
	"github.com/vaayne/dex/internal/channel/wechat"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/dream"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/event"
	"github.com/vaayne/dex/internal/host/loginenv"
	"github.com/vaayne/dex/internal/host/sysops"
	"github.com/vaayne/dex/internal/host/workspacelock"
	"github.com/vaayne/dex/internal/live"
	"github.com/vaayne/dex/internal/pluginhost"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/scheduler"
	"github.com/vaayne/dex/internal/server"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/settings"
	tasksvc "github.com/vaayne/dex/internal/task"
	tasktools "github.com/vaayne/dex/internal/task/tools"
	"github.com/vaayne/dex/internal/upload"
	"github.com/vaayne/dex/internal/vault"
)

// DefaultBotID is the bot that the web UI talks to.
const DefaultBotID = "default"

// Config configures an App.
type Config struct {
	// AccountProviderTransport connects account tests to a local model endpoint.
	AccountProviderTransport http.RoundTripper
	// AccountMCPTransport connects account tests to a local MCP and OAuth service.
	AccountMCPTransport http.RoundTripper
	ListenAddr          netip.AddrPort
	DataDir             string
	Home                string
	ToolEnv             map[string]string
	// LoginEnv captures the login shell environment for tools, started from ToolEnv; nil keeps
	// ToolEnv.
	LoginEnv  func(ctx context.Context, base map[string]string) (map[string]string, error)
	FakeModel bool
	// CLITimeout limits CLI idle time. Zero uses the engine default.
	CLITimeout time.Duration
	// CLIMCPURL is the local server endpoint for CLI tools. Leave it empty to disable the bridge.
	CLIMCPURL string
	// DexOARScript overrides the embedded dex-oar bundle script path in tests.
	DexOARScript string
	// TelegramAPIURL replaces https://api.telegram.org, for example for a local Bot API server.
	TelegramAPIURL string
	// SkillCatalogURL, McpRegistryURL, and ModelsDevURL set catalog origins for tests.
	SkillCatalogURL string
	McpRegistryURL  string
	ModelsDevURL    string
	// FeishuAPIURL and FeishuAccountsURL replace the platform boundaries in tests.
	FeishuAPIURL      string
	FeishuAccountsURL string
	// Wechat API and CDN overrides connect integration tests to local HTTP servers.
	WechatAPIURL     string
	WechatCDNURL     string
	WechatHTTPClient *http.Client
	// Version is the version that GET /api/health reports.
	Version string
	// WebHandler serves the web UI at /. If nil, no web UI is served.
	WebHandler http.Handler
	// DreamEvery is the shortest time between two dreams; zero means 24 hours.
	DreamEvery time.Duration
	// AutomationCheck is the time between two checks for due automations; zero means 1 minute.
	AutomationCheck time.Duration
	// Background sets the limits of background commands; a zero field takes its default.
	Background background.Limits
	// ExecEnv overrides the Bot's Runner backend. A nil value uses the default manager.
	ExecEnv runner.Provider
	// SSHProgram replaces the ssh executable used by the SSH Runner in tests.
	SSHProgram string
	// E2BAPIURL and E2BEnvdURL replace the E2B Cloud and sandbox envd endpoints in tests.
	E2BAPIURL  string
	E2BEnvdURL string
	// Token is the access token that the API requires. Empty means the stored token when
	// RequireToken is set, and no authentication otherwise.
	Token        string
	RequireToken bool
	// BuiltinPlugins are JS packages that the Owner can install without a restart.
	BuiltinPlugins []pluginhost.Builtin
	// PluginHTTPClient replaces the public-address client of dex.fetch, for a local upstream in tests.
	PluginHTTPClient *http.Client
	// PluginPollCheck is the time between two checks for due plugin polls; zero means 15 seconds.
	PluginPollCheck time.Duration
	// System operations hooks (optional overrides for tests and cmd/dex re-exec).
	Executable         string
	ReleaseBase        string
	Logs               *sysops.LogBuffer
	RequestRestart     func(execPath string)
	SystemWaitInterval time.Duration
	SystemWaitTimeout  time.Duration
	SystemRestartDelay time.Duration

	afterBotDeleteCommit func(context.Context)
	botDeletionRetry     time.Duration
}

// App is a running control process.
type App struct {
	chats           *account.Chats
	dataLock        *os.File
	db              *sql.DB
	engine          *engine.Bots
	pluginHost      *pluginhost.Service
	envs            *runner.Manager
	accountRunners  *runner.Runners
	accountChannels *accountChannelHub
	sysops          *sysops.Manager
	handler         http.Handler
	bots            *channelRegistry
	jobs            *scheduler.Scheduler
	background      *background.Manager
	cancel          context.CancelFunc
	wg              sync.WaitGroup
	deletionMu      sync.Mutex
	deletionClosed  bool
}

// SetDexOARScript overrides the embedded dex-oar bundle script path for tests.
func (a *App) SetDexOARScript(path string) {
	a.engine.Catalog.SetDexOARConfig(dexoar.Config{ScriptPath: path})
}

// Start restores task cancellation, applies settings, and starts business services.
func Start(ctx context.Context, cfg Config) (_ *App, err error) {
	lock, err := workspacelock.Acquire(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, workspacelock.Release(lock))
		}
	}()
	conn, err := db.Open(ctx, filepath.Join(cfg.DataDir, "control.sqlite"))
	if err != nil {
		return nil, err
	}
	q := sqlc.New(conn)
	legacy, err := q.LegacyAccessAllowed(ctx)
	if err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	if legacy.Valid && !legacy.Bool {
		prefs := settings.New(conn, nil, nil, nil)
		runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		chats := account.NewChats(runCtx, conn, cfg.DataDir, cfg.AccountProviderTransport, prefs)
		changes := new(change.Broker)
		chats.SetArtifactChanges(changes)
		sessions := session.New(conn, nil, time.Now, nil, func(sessionID int64) {
			if row, err := q.GetSession(runCtx, sessionID); err == nil {
				changes.PublishFor(row.UserID, change.TopicSessions, change.TopicBoard)
			}
		})
		sessions.Changes = changes
		automations := automation.New(q, sessions, time.Now)
		automations.Changes = changes
		tasks := tasksvc.New(conn, sessions.WakeSession)
		tasks.SetOnChange(func(user string) { changes.PublishFor(user, change.TopicBoard) })
		tasks.SetDeliveryAuthorization(account.PinTaskDelivery)
		sessions.ConfigureTasks(tasks)
		sessions.ConfigureAccountTasks(session.AccountTaskExecution{
			ToolSource: account.TaskToolSource,
			Check:      account.CheckTaskDelivery,
			Submit: func(ctx context.Context, delivery sqlc.Session, input engine.Input) (*engine.Submission, error) {
				chat, err := chats.For(delivery.UserID)
				if err != nil {
					return nil, err
				}
				return chat.SubmitTaskDelivery(ctx, delivery, input)
			},
			Stop: func(ctx context.Context, delivery sqlc.Session) error {
				chat, err := chats.For(delivery.UserID)
				if err != nil {
					return err
				}
				return chat.StopTaskDelivery(ctx, delivery)
			},
			Denied: account.ErrDenied,
		})
		automationExecution := &session.AccountAutomationExecution{
			Pin: account.PinAutomation, Check: account.CheckAutomationRun, Denied: account.ErrDenied,
			Submit: func(ctx context.Context, conv sqlc.Session, input engine.Input, grant string) (*engine.Submission, error) {
				chat, err := chats.For(conv.UserID)
				if err != nil {
					return nil, err
				}
				return chat.SubmitBackground(ctx, conv, input, grant)
			},
		}
		sessions.ConfigureAccountAutomations(automationExecution)
		automations.ConfigureAccounts(conn, automationExecution)
		taskTools := tasktools.New(conn)
		taskTools.ConfigureTasks(tasks)
		taskTools.ConfigureSource(account.TaskToolSource)
		chats.SetTaskTools(taskTools)
		eventAuthorization := &event.AccountAuthorization{
			Pin: func(ctx context.Context, q *sqlc.Queries, user, bot string) (string, error) {
				return account.PinTaskDelivery(ctx, q, sqlc.Session{UserID: user, BotID: bot})
			},
			Check: account.CheckEventGrant, Denied: account.ErrDenied,
		}
		events := event.New(conn, tasks)
		events.Account, events.Changes = eventAuthorization, changes
		sessions.ConfigureAccountEvents(&session.AccountEventExecution{
			Authorization: eventAuthorization,
			Submit: func(ctx context.Context, conv sqlc.Session, input engine.Input, grant string) (*engine.Submission, error) {
				chat, err := chats.For(conv.UserID)
				if err != nil {
					return nil, err
				}
				return chat.SubmitBackground(ctx, conv, input, grant)
			},
		})
		chats.SetEventTools(sessions)
		events.OnEventSubscription = func(ctx context.Context, id string) {
			if err := sessions.WakeEventSubscription(ctx, id); err != nil && ctx.Err() == nil {
				slog.Error("queue account Event batch", "err", err)
			}
		}

		secrets, err := vault.Open(ctx, conn, cfg.DataDir)
		if err != nil {
			cancel()
			return nil, errors.Join(err, conn.Close())
		}
		chats.SetIntegrationVault(secrets, cfg.AccountMCPTransport)
		eventHost, err := pluginhost.NewAccountEvents(ctx, conn, events, secrets, cfg.DataDir, eventAuthorization)
		if err != nil {
			cancel()
			return nil, errors.Join(err, conn.Close())
		}
		machines := runner.NewAccountRunners(conn)
		var accountMCP *engine.CLIMCP
		if cfg.CLIMCPURL != "" {
			accountMCP, err = engine.NewCLIMCP(runCtx, cfg.CLIMCPURL)
			if err != nil {
				cancel()
				machines.Close()
				return nil, errors.Join(err, eventHost.Close(), conn.Close())
			}
		}
		chats.SetCLI(machines, accountMCP)
		channelHub := newAccountChannelHub(runCtx, conn, cfg, sessions, chats, changes, secrets)
		system := sysops.New(sysops.Config{DB: conn, DataDir: cfg.DataDir, Version: cfg.Version})
		apiHandler := server.NewWithContext(runCtx, server.Config{
			System:    system,
			AccountDB: conn, AccountChat: chats.For, AccountProviderTransport: cfg.AccountProviderTransport, AccountVault: secrets, Settings: prefs, Tasks: tasks, Sessions: sessions,
			Automations: automations, Changes: changes, Version: cfg.Version, Events: events, PluginHost: eventHost,
			Runners: machines, CLIMCP: accountMCP, DataDir: cfg.DataDir, ReleaseBase: cfg.ReleaseBase,
			SSHHome: cfg.Home,
			Pairing: channelHub.pairing, Feishu: channelHub.feishu, Wechat: channelHub.wechat, Telegram: channelHub.telegram,
			ChannelWebhooks: http.HandlerFunc(channelHub.webhook),
			SkillCatalogURL: cfg.SkillCatalogURL, McpRegistryURL: cfg.McpRegistryURL,
		})
		mux := http.NewServeMux()
		mux.Handle("/api/", apiHandler)
		mux.Handle("/hooks/", apiHandler)
		mux.Handle(pairing.ChannelApprovalPath, apiHandler)
		mux.Handle("/machine/", apiHandler)
		mux.Handle("/mcp/", apiHandler)
		mux.Handle("/install-machine.sh", apiHandler)
		mux.Handle("/machine-release/", apiHandler)
		if cfg.WebHandler != nil {
			mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet && r.Method != http.MethodHead {
					w.Header().Set("Allow", "GET, HEAD")
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				cfg.WebHandler.ServeHTTP(w, r)
			})
		}
		jobs := scheduler.New()
		if err := jobs.Every("task-due-checks", cmp.Or(cfg.AutomationCheck, time.Minute), func(ctx context.Context) {
			if err := tasks.ReconcileDue(ctx, time.Now()); err != nil && ctx.Err() == nil {
				slog.Error("reconcile account Tasks", "err", err)
			}
		}); err != nil {
			cancel()
			jobs.Close()
			machines.Close()
			return nil, errors.Join(err, eventHost.Close(), conn.Close())
		}
		if err := jobs.Every("automations", cmp.Or(cfg.AutomationCheck, time.Minute), func(ctx context.Context) {
			if err := automations.Check(ctx); err != nil && ctx.Err() == nil {
				slog.Error("dispatch account Automations", "err", err)
			}
		}); err != nil {
			cancel()
			jobs.Close()
			machines.Close()
			return nil, errors.Join(err, eventHost.Close(), conn.Close())
		}
		if err := jobs.Every("event-sorting", time.Second, func(ctx context.Context) {
			if err := sessions.FireDueEventSessions(ctx); err != nil && ctx.Err() == nil {
				slog.Error("dispatch account Event batches", "err", err)
			}
		}); err != nil {
			cancel()
			jobs.Close()
			machines.Close()
			return nil, errors.Join(err, eventHost.Close(), conn.Close())
		}
		if err := channelHub.restore(); err != nil { //nolint:contextcheck // Channel transports use the app lifetime.
			cancel()
			channelHub.close() //nolint:contextcheck // Shutdown joins the app lifetime.
			jobs.Close()
			machines.Close()
			return nil, errors.Join(err, chats.Close(context.WithoutCancel(ctx)), eventHost.Close(), conn.Close())
		}
		app := &App{dataLock: lock, db: conn, chats: chats, accountRunners: machines, accountChannels: channelHub, pluginHost: eventHost, sysops: system, jobs: jobs, cancel: cancel, handler: mux}
		app.wg.Go(func() { sessions.Run(runCtx) })
		jobs.Start(runCtx)
		return app, nil
	}
	if !legacy.Valid {
		return nil, errors.Join(errors.New("account isolation is required for this database"), conn.Close())
	}
	if cfg.Token == "" && !cfg.RequireToken {
		configured, err := q.HasDockerHosts(ctx)
		if err != nil {
			return nil, errors.Join(err, conn.Close())
		}
		if configured {
			return nil, errors.Join(errors.New("owner authentication is required for Docker management hosts"), conn.Close())
		}
	}
	err = q.CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{
		ID: DefaultBotID, Name: "Dex", CreatedAt: time.Now().UnixMilli(),
	})
	if err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	// One vault serves the engine, plugin host, and Telegram. Import the legacy age files first.
	secrets, err := vault.Open(ctx, conn, cfg.DataDir)
	if err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	if err := secrets.ImportLegacy(ctx); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	jobs := scheduler.New()

	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	var (
		artifacts    *artifact.Service
		sessions     *session.Service
		routineTools *automation.ToolService
		prefs        *settings.Service
		botsService  *bot.Service
		hub          *live.Hub
		bots         *channelRegistry
	)
	wakeSession := func(id int64) { sessions.WakeSession(id) }
	bg := background.New(conn, time.Now, cfg.Background, session.StoreProcessWake, wakeSession)
	// A previous run owned the processes of running commands. This must precede any new command.
	if err := bg.Recover(ctx); err != nil {
		cancel()
		jobs.Close()
		return nil, errors.Join(err, conn.Close())
	}
	changes := new(change.Broker)
	bg.SetOnStateChange(func() { changes.Publish(change.TopicBoard) })
	tasks := tasksvc.New(conn, wakeSession)
	events := event.New(conn, tasks)
	events.Changes = changes
	tasks.SetOnChange(func(string) { changes.Publish(change.TopicBoard) })
	// These tools bind to services that exist only after the engine.
	botTools := &bot.Tools{}
	var channelTools pairing.ChannelTools
	taskToolService := tasktools.New(conn)
	taskToolService.ConfigureTasks(tasks)
	taskTools := taskToolService.Handlers()
	envs := runner.NewManager(runner.ManagerConfig{
		DataDir:    cfg.DataDir,
		Queries:    q,
		DB:         conn,
		SSHProgram: cfg.SSHProgram,
		E2BAPIURL:  cfg.E2BAPIURL,
		E2BEnvdURL: cfg.E2BEnvdURL,
	})
	execProvider := cfg.ExecEnv
	if execProvider == nil {
		execProvider = envs
	}
	// The plugin host starts after the engine. A Bot opens only after Start returns.
	var pluginHost *pluginhost.Service
	var cliMCP *engine.CLIMCP
	if cfg.CLIMCPURL != "" {
		cliMCP, err = engine.NewCLIMCP(runCtx, cfg.CLIMCPURL)
		if err != nil {
			cancel()
			jobs.Close()
			return nil, errors.Join(err, envs.Close(context.WithoutCancel(ctx)), conn.Close())
		}
	}
	native, err := engine.New(engine.Config{
		MCPServers: engine.NewMCPStore(conn),
		BotExists:  q.BotExists,
		Vault:      secrets,
		DataDir:    cfg.DataDir,
		Home:       cfg.Home,
		BaseEnv:    cfg.ToolEnv,
		LoginEnv:   cfg.LoginEnv,
		ExecEnv:    execProvider,
		SessionRunner: func(ctx context.Context, ref engine.Ref) (string, error) {
			return sessions.SessionRunner(ctx, ref)
		},
		OpenUpload: func(botID, uploadID string) (io.ReadCloser, engine.Attachment, error) {
			return upload.New(bot.Home(cfg.DataDir, botID)).Open(uploadID)
		},
		CLITimeout: cfg.CLITimeout,
		CLIRunners: envs.Runners(),
		CLITurn: func(ctx context.Context, request engine.CLIRequest, stream engine.CLIStream) (string, string) {
			return sessions.RunCLITurn(ctx, request, stream)
		},
		OnModelsDiscovered: func() { changes.Publish(change.TopicBoard, change.TopicSettings) },
		ModelsDevURL:       cfg.ModelsDevURL,
		FakeModel:          cfg.FakeModel,
		FakeInputSuffixes:  session.ModelSuffixes(),
		Extensions: func(ctx context.Context, rt engine.ExtensionRuntime) engine.ExtensionSet {
			id := rt.BotID
			sessionHandlers := session.Handlers{
				Sessions: session.Tools{
					Update: sessions.ToolSessionUpdate,
					New:    sessions.ToolSessionNew, Send: sessions.ToolSessionSend,
					Stop: sessions.ToolSessionStop, Compact: sessions.ToolSessionCompact,
					Fork: sessions.ToolSessionFork, List: sessions.ToolSessionList, Read: sessions.ToolSessionRead, Search: sessions.ToolSessionSearch,
				},
				Runners: func(ctx context.Context, c engine.TaskContext) ([]engine.RunnerInfo, error) {
					return prefs.SessionRunners(ctx, c.BotID)
				},
			}
			outbox := session.OutboxTools{
				NotifyUser:   sessions.ToolNotify,
				ReportParent: sessions.ToolReportParent,
			}
			artifactTools := sessions.ArtifactTools()
			botHandlers := botTools.Handlers()
			optional := []*engine.Extension{
				prefs.PreviewTools(id, rt.CLITools, sessions),
				session.FrontDeskExtension(rt.CLITools), session.OutboxExtension(id, rt.CLITools, outbox), session.ChildOutboxExtension(id, rt.CLITools, outbox),
				session.AskUserExtension(id, rt.CLITools, sessions.ToolAskUser), bot.ReadExtension(id, rt.CLITools, botHandlers), bot.ManageExtension(id, rt.CLITools, botHandlers), prefs.ProviderTools(id, rt.CLITools, sessions),
			}
			optional = append(optional, pairing.ChannelExtensions(id, pairing.ChannelTools{
				Read: func(ctx context.Context, c engine.TaskContext, view, bot string) (any, error) {
					return channelTools.Read(ctx, c, view, bot)
				},
				Request: func(ctx context.Context, c engine.TaskContext, bot, op, target string) (any, error) {
					return channelTools.Request(ctx, c, bot, op, target)
				},
			})...)
			if pluginHost != nil {
				optional = append(optional, pluginManagementExtension(rt, pluginHost, sessions.PluginToolCaller))
			}
			optional = append(optional, sessions.EventExtensions(id, pluginHost.ReadReviewDiff)...)
			optional = append(optional, tasktools.TaskExtension(id, rt.CLITools, taskTools), engine.TaskDeliveryTools(), session.ChildExtension(rt.CLITools),
				session.DreamMessageExtension(id, rt.CLITools, sessions.ToolReadDreamMessage), session.RoutineCheckInstructions(),
				session.ArtifactExtension(id, rt.CLITools, artifactTools), session.GenUIExtension())
			return engine.ExtensionSet{
				Before: map[string][]*engine.Extension{
					"tool-search": {session.CheckExtension(id, rt.CLITools, sessions.ToolReportCheck)},
					"vault": {
						prefs.PromptTools(id, rt.CLITools),
						automation.ToolExtension(id, rt.CLITools, automation.ToolHandlers{
							List: routineTools.List, Get: routineTools.Get, Create: routineTools.Create, Update: routineTools.Update, Run: routineTools.Run,
						}),
						session.Extension(id, rt.CLITools, sessionHandlers), session.ReadExtension(id, rt.CLITools, sessionHandlers),
						session.MonitorExtension(rt, session.MonitorTools{
							StartProcess: sessions.ToolProcessStart,
							Set:          sessions.ToolMonitorSet, List: sessions.ToolMonitorList, Stop: sessions.ToolMonitorStop,
						}),
					},
					"memory-context": {session.WorkLoopExtension(rt.CLITools)},
				},
				Optional: optional,
				Plugins:  botPluginTools(ctx, pluginHost, rt),
			}
		},
		InputExtensions: inputExtensions,
		HideToolArguments: func(name string) bool {
			return pairing.IsChannelTool(name) || name == "provider_create" || name == "provider_update"
		},
		ContextWindow: func(ctx context.Context, botID string) int {
			window, err := q.EffectiveContextWindow(ctx, botID)
			if err != nil {
				slog.Warn("read context window cap", "agent", botID, "err", err)
				return 0
			}
			return int(window)
		},
		FallbackModel: func(ctx context.Context, botID string) engine.ModelRef {
			row, err := q.GetBot(ctx, botID)
			if err != nil {
				return engine.ModelRef{}
			}
			return engine.ModelRef{Provider: row.FallbackProvider, ModelID: row.FallbackModelID}
		},
	})
	if err != nil {
		cancel()
		jobs.Close()
		return nil, errors.Join(err, envs.Close(context.WithoutCancel(ctx)), conn.Close())
	}
	if cfg.DexOARScript != "" {
		native.Catalog.SetDexOARConfig(dexoar.Config{ScriptPath: cfg.DexOARScript})
	}
	artifacts = artifact.New(cfg.DataDir, native.ReadWorkspaceFile)
	taskToolService.Artifacts = artifacts
	artifacts.Changes = changes
	bg.ConfigureEnvOpener(native.ExecEnv)
	sessions = session.New(conn, native, time.Now, func(key string) { bots.Notify(key) }, func(id int64) {
		hub.Changed(id)
		if changes.HasSubscribers() {
			linked, err := q.HasTaskSession(runCtx, id)
			if err != nil && runCtx.Err() == nil {
				slog.Error("check Task conversation", "err", err)
			}
			if linked {
				changes.Publish(change.TopicBoard)
			}
		}
	})
	sessions.Changes = changes
	sessions.ConfigureArtifacts(artifacts)
	sessions.ConfigureTasks(tasks)
	sessions.ConfigureBackground(bg)
	automations := automation.New(q, sessions, time.Now)
	automations.Changes = changes
	automations.ConfigureRunnerStatus(envs.Status)
	automations.ConfigureProjects(native.ResolveProjectPath)
	// Check admits due Automations one at a time. An offline SSH host can delay
	// the others by this timeout. Probe in parallel if many Automations use SSH.
	automations.ConfigureProbe(func(ctx context.Context, botID, runnerID string) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		h, err := envs.Open(ctx, botID, runnerID)
		if err != nil {
			return err
		}
		return h.Close(context.WithoutCancel(ctx))
	})
	routineTools = automation.NewToolService(conn, automations, sessions.WakeSession)
	routineTools.ConfigureChannelOrigins(sessions.UserOrigin)
	hub = live.New(sessions, native)
	bots = &channelRegistry{ctx: runCtx, db: conn, sessions: sessions, changes: changes, managers: make(map[string]*botChannels)}
	sessions.ConfigureChannelReceipts(bots.reactionIntake, bots.reactionAdmission)
	bindSessionChannels(sessions)
	taskToolService.ConfigureChannelOrigins(sessions.UserOrigin)
	taskToolService.ConfigureAttachmentCopy(taskAttachmentCopy(cfg.DataDir, native))

	a := &App{db: conn, engine: native, envs: envs, bots: bots, jobs: jobs, background: bg, cancel: cancel}
	defer func() { //nolint:contextcheck // Shutdown joins the app lifetime.
		if err != nil {
			err = errors.Join(err, a.Close())
		}
	}()
	// An upgrade error keeps the old files and stops the start, so the next start retries.
	if err := artifacts.Start(); err != nil {
		return nil, err
	}
	a.pluginHost, err = pluginhost.New(ctx, conn, events, secrets, cfg.DataDir, cfg.BuiltinPlugins, cfg.PluginHTTPClient)
	if err != nil {
		return nil, err
	}
	pluginHost = a.pluginHost
	pluginHost.EventSessionModelReady = sessions.EventSessionModelReady
	events.OnEventSubscription = func(ctx context.Context, id string) {
		if err := sessions.WakeEventSubscription(ctx, id); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "queue events for triage", "subscriptionId", id, "err", err)
		}
	}
	a.pluginHost.ConfigureTools(taskToolService, func(botID string) { native.MarkStale(botID, "plugin tools changed") })
	if err := a.pluginHost.StartSources(runCtx); err != nil {
		return nil, err
	}
	if err := jobs.Every("plugin-polls", cmp.Or(cfg.PluginPollCheck, pluginhost.PollCheck), a.pluginHost.PollDue); err != nil {
		return nil, err
	}
	setTelegram := func(botID string, config *telegram.Config) {
		channels := bots.Bot(botID)
		uploads := upload.New(bot.Home(cfg.DataDir, botID))
		if config == nil {
			channels.Set("telegram", nil) //nolint:contextcheck // Manager owns the app lifetime, not the settings request.
			if err := channels.CleanupTelegramAlbums(runCtx, uploads); err != nil {
				slog.Warn("telegram: album cleanup", "err", err)
			}
			return
		}
		config.Uploads = uploads
		config.Speech = prefs.SpeechEndpoint
		channels.Set("telegram", telegram.New(*config, channels)) //nolint:contextcheck // Manager owns the app lifetime, not the settings request.
	}
	prefs = settings.New(conn, native.Catalog, native, envs)
	if err := prefs.LoadPreview(runCtx, cfg.ListenAddr, cfg.Token != "" || cfg.RequireToken); err != nil {
		return nil, err
	}
	prefs.Changes = changes
	if err := prefs.ApplyOnePassword(ctx); err != nil {
		return nil, err
	}
	pendingDeletes, err := q.ListBotDeletions(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range pendingDeletes {
		native.MarkDeleted(row.BotID)
	}
	if err := sessions.RecoverSessions(ctx); err != nil {
		return nil, err
	}
	discovery, err := prefs.RegisterStartupProviders(runCtx)
	if err != nil {
		return nil, err
	}
	channelMu := new(sync.Mutex)
	telegramSetup := telegram.NewSetup(q, conn, channelMu, cfg.TelegramAPIURL, secrets, setTelegram, func(id string) channel.Status {
		return bots.Status(id, "telegram")
	})
	if err := telegramSetup.LoadManager(ctx); err != nil {
		slog.Warn("telegram: could not open the manager credential")
	}
	botsService = bot.New(q, conn, channelMu, prefs.ResolveModel)
	botsService.Changes = changes
	botsService.RunningChannelCount = bots.RunningCount
	botsService.ResolvePath = native.ResolveProjectPath
	botsService.ChangeRunner = sessions.ChangeDefaultRunner
	botsService.OnRunnerChanged = func(changeCtx context.Context, botID, oldEnvID, oldSandboxID string) {
		if err := native.CloseBot(changeCtx, botID); err != nil {
			// Input that moved with the change can be admitted already. Reload when idle, so the
			// earlier resources cannot stay open.
			native.MarkStale(botID, "the default Runner changed")
		}
		if err := envs.ReleaseBot(changeCtx, botID, oldEnvID, oldSandboxID); err != nil {
			slog.Warn("release the earlier Runner of a bot", "agent", botID, "err", err)
		}
		// Admission of the moved input waits for no retry delay.
		sessions.RetryNow()
	}
	*botTools = bot.Tools{Bots: botsService, Sessions: sessions, Extensions: native.Extensions}
	sessions.ConfigureSessions(prefs.ResolveSession)
	var feishuSetup *feishu.SetupService
	setFeishu := func(botID string, config *feishu.Config) { //nolint:contextcheck // The manager owns the bot lifetime.
		manager := bots.Bot(botID).Manager
		uploads := upload.New(bot.Home(cfg.DataDir, botID))
		if config == nil {
			manager.Set("feishu", nil)
			return
		}
		manager.Set("feishu", feishu.New(*config, manager, uploads, func(ctx context.Context, owner, code string) (bool, error) {
			return feishuSetup.Pair(ctx, botID, owner, code)
		}))
	}
	feishuSetup = feishu.NewSetup(q, conn, channelMu, cfg.FeishuAPIURL, cfg.FeishuAccountsURL, setFeishu, func(id string) channel.Status {
		return bots.Status(id, "feishu")
	})
	wxOptions := wechat.Options{APIURL: cfg.WechatAPIURL, CDNURL: cfg.WechatCDNURL, HTTPClient: cfg.WechatHTTPClient, Version: cfg.Version}
	setWechat := func(botID string, config *wechat.Config) { //nolint:contextcheck // bot lifetime belongs to the manager
		manager := bots.Bot(botID).Manager
		uploads := upload.New(bot.Home(cfg.DataDir, botID))
		if config == nil {
			manager.Set("wechat", nil)
			return
		}
		manager.Set("wechat", wechat.New(*config, wxOptions, q, manager, uploads))
	}
	wechatSetup := wechat.NewSetup(q, conn, channelMu, wxOptions, setWechat, func(id string) channel.Status {
		return bots.Status(id, "wechat")
	})
	pairings := pairing.New(q, channelMu, telegramSetup, feishuSetup, wechatSetup)
	channelTools = pairings.ChannelToolHandlers(sessions)
	var cancelMCPFlows func(string)
	reclaim := func(ctx context.Context, deleted db.DeletedBot, lease *engine.DeleteLease) {
		reconcileBotDeletion(ctx, cfg.DataDir, q, native, envs, pairings, cancelMCPFlows, deleted, lease)
	}
	sessions.StartBotDeletion = func(ctx context.Context, deleted db.DeletedBot, lease *engine.DeleteLease, release func()) bool {
		if cfg.afterBotDeleteCommit != nil {
			cfg.afterBotDeleteCommit(ctx)
		}
		return a.startBotDeletion(func() {
			defer release()
			reclaim(runCtx, deleted, lease)
		})
	}
	sessions.ReclaimBotDeletion = func(ctx context.Context, deleted db.DeletedBot) { reclaim(ctx, deleted, nil) }
	activeBots, err := q.ListBots(ctx)
	if err != nil {
		return nil, err
	}
	// The stored token always exists, so `dex token` works before the host changes.
	stored, err := prefs.AccessToken(ctx)
	if err != nil {
		return nil, err
	}
	token := cfg.Token
	if token == "" && cfg.RequireToken {
		token = stored
	}

	logs := cfg.Logs
	if logs == nil {
		logs = sysops.NewLogBuffer(0)
	}
	sys := sysops.New(sysops.Config{
		DB:                 conn,
		DataDir:            cfg.DataDir,
		Version:            cfg.Version,
		Executable:         cfg.Executable,
		ReleaseBase:        cfg.ReleaseBase,
		Logs:               logs,
		AcquireMaintenance: sessions.AcquireMaintenance,
		ReleaseMaintenance: sessions.ReleaseMaintenance,
		RequestRestart:     cfg.RequestRestart,
		IsBusyErr:          func(err error) bool { return errors.Is(err, session.ErrMaintenanceBusy) },
		WaitInterval:       cfg.SystemWaitInterval,
		WaitTimeout:        cfg.SystemWaitTimeout,
		RestartDelay:       cfg.SystemRestartDelay,
	})
	a.sysops = sys

	forRunnerBots := func(ctx context.Context, id string, fn func(string)) {
		bots, err := q.ListActiveBotsByRunner(ctx, id)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("find bots that use the Runner", "runner", id, "err", err)
			}
			return
		}
		for _, bot := range bots {
			fn(bot.ID)
		}
	}
	// Restore the default even when no input is waiting for the machine.
	envs.Runners().OnOnline(func(id string) {
		envs.Docker().Reconcile(runCtx, id)
		forRunnerBots(runCtx, id, func(botID string) { native.MarkRestorable(runCtx, botID) })
		sessions.RetryNow()
		changes.Publish(change.TopicSessions, change.TopicBoard)
	})
	// Queued input of the machine now waits for it.
	envs.Runners().OnOffline(func(string) { changes.Publish(change.TopicSessions, change.TopicBoard) })
	sessions.ConfigureCLIMCP(cliMCP)
	a.handler = server.NewWithContext(runCtx, server.Config{
		SSHHome:                 cfg.Home,
		CLIMCP:                  cliMCP,
		WebHandler:              cfg.WebHandler,
		ChannelWebhooks:         http.HandlerFunc(bots.webhook),
		Pairing:                 pairings,
		BindMCPFlowCancellation: func(cancel func(string)) { cancelMCPFlows = cancel },
		Telegram:                telegramSetup,
		Feishu:                  feishuSetup,
		Wechat:                  wechatSetup,
		SkillCatalogURL:         cfg.SkillCatalogURL,
		McpRegistryURL:          cfg.McpRegistryURL,
		Tasks:                   tasks,
		Events:                  events,
		Changes:                 changes,
		PluginHost:              a.pluginHost,
		Engine:                  native,
		Envs:                    envs,
		RunnerChanged: func(ctx context.Context, id string) {
			forRunnerBots(context.WithoutCancel(ctx), id, func(botID string) {
				native.MarkStale(botID, "Runner settings")
			})
			native.MarkRunnerChanged(id)
			if native.Catalog.ResetRunnerQuota(id) {
				changes.Publish(change.TopicSettings)
			}
		},
		Runners:     envs.Runners(),
		System:      sys,
		ReleaseBase: cfg.ReleaseBase,
		Sessions:    sessions, Automations: automations, Settings: prefs, Bots: botsService, Artifacts: artifacts, Live: hub, DataDir: cfg.DataDir, Version: cfg.Version, Token: token,
	})
	reconcileDeletes := func(ctx context.Context) {
		rows, err := q.ListBotDeletions(ctx)
		if err != nil {
			slog.Warn("list Bot deletions", "err", err)
			return
		}
		for _, row := range rows {
			deleted, err := pendingBotDeletion(row)
			if err != nil {
				slog.Warn("invalid Bot deletion receipt", "bot", row.BotID)
				continue
			}
			sessions.ReconcileBotDeletion(ctx, deleted)
		}
	}
	reconcileDeletes(ctx)
	if err := jobs.Every("bot-deletions", cmp.Or(cfg.botDeletionRetry, time.Minute), reconcileDeletes); err != nil {
		return nil, err
	}

	if err := jobs.Every("models-dev-sync", 24*time.Hour, func(ctx context.Context) {
		native.Catalog.SyncModelsDev(ctx)
	}); err != nil {
		return nil, err
	}
	a.wg.Go(func() { native.Catalog.SyncModelsDev(runCtx) })
	a.wg.Go(func() { sessions.Run(runCtx) })
	a.wg.Go(func() { runReloads(runCtx, native, sessions) })
	a.wg.Go(func() {
		select {
		case <-discovery.Done():
			sessions.Wake()
		case <-runCtx.Done():
		}
	})
	every := cmp.Or(cfg.DreamEvery, 24*time.Hour)
	dreamer := dream.New(q, sessions.EnqueueDream, every, time.Now)
	if err := jobs.Every("dream", min(every, time.Hour), dreamer.Check); err != nil {
		return nil, err
	}
	// Each durable scan runs at startup and on its own ticker. A failed
	// item remains due; a slow Runner probe cannot hold another scan.
	for _, job := range []struct {
		name   string
		period time.Duration
		scan   func(context.Context) error
	}{
		{"task-due-checks", cmp.Or(cfg.AutomationCheck, time.Minute), func(ctx context.Context) error { return tasks.ReconcileDue(ctx, time.Now()) }},
		{"automations", cmp.Or(cfg.AutomationCheck, time.Minute), automations.Check},
		{"event-sessions", cmp.Or(cfg.AutomationCheck, time.Minute), sessions.FireDueEventSessions},
		{"event-retention", 24 * time.Hour, func(ctx context.Context) error {
			_, err := events.ClearExpiredBodies(ctx, time.Now())
			return err
		}},
		{"monitors", min(cmp.Or(cfg.AutomationCheck, 5*time.Second), 5*time.Second), sessions.FireDueMonitors},
	} {
		if err := jobs.Every(job.name, job.period, func(ctx context.Context) {
			if err := job.scan(ctx); err != nil && ctx.Err() == nil {
				slog.Error("dispatch due work", "job", job.name, "err", err)
			}
		}); err != nil {
			return nil, err
		}
	}
	if err := jobs.Every("channel-webhook-prune", time.Hour, func(ctx context.Context) {
		cutoff := time.Now().Add(-(channel.WebhookRetention + channel.WebhookFutureSkew)).UnixMilli()
		if err := q.PruneHandledChannelWebhooks(ctx, cutoff); err != nil && ctx.Err() == nil {
			slog.Warn("prune handled channel webhooks", "err", err)
		}
	}); err != nil {
		return nil, err
	}
	if err := jobs.Every("telegram-manager", time.Second, telegramSetup.ManagerPoll()); err != nil {
		return nil, err
	}
	for _, bot := range activeBots {
		tg, err := telegramSetup.Config(ctx, bot.ID)
		if err != nil {
			return nil, err
		}
		wx, err := wechatSetup.Config(ctx, bot.ID)
		if err != nil {
			return nil, err
		}
		fs, err := feishuSetup.Config(ctx, bot.ID)
		if err != nil {
			return nil, err
		}
		if tg == nil || db.CanStartChannel(ctx, q, bot.ID) {
			setTelegram(bot.ID, tg)
		}
		setFeishu(bot.ID, fs)
		if wx == nil || db.CanStartChannel(ctx, q, bot.ID) {
			setWechat(bot.ID, wx)
		}
	}
	jobs.Start(runCtx)
	a.dataLock = lock
	return a, nil
}

// Handler serves the API and the web UI.
func (a *App) Handler() http.Handler { return a.handler }

// Cancel stops background operations and CLI grants without closing their resources.
// Call Close after active requests return.
func (a *App) Cancel() { a.cancel() }

// Close stops business services, closes native execution, and closes business storage.
func (a *App) Close() error {
	if a.chats != nil {
		a.sysops.Close()
		a.Cancel()
		a.accountChannels.close()
		a.accountRunners.Close()
		a.jobs.Close()
		a.wg.Wait()
		return errors.Join(a.chats.Close(context.Background()), a.pluginHost.Close(), a.db.Close(), workspacelock.Release(a.dataLock))
	}
	a.deletionMu.Lock()
	a.deletionClosed = true
	a.deletionMu.Unlock()
	a.sysops.Close()
	a.jobs.Close()
	a.bots.Close()
	a.Cancel()
	a.wg.Wait()
	a.background.Close()
	// Close the engine first. It cancels running plugin tools, so the native runtime keeps them as interrupted.
	engineErr := a.engine.Close(context.Background())
	err := errors.Join(engineErr, a.pluginHost.Close(), a.envs.Close(context.Background()), a.db.Close())
	if a.dataLock != nil {
		err = errors.Join(err, workspacelock.Release(a.dataLock))
	}
	return err
}

// ApplyHostEnv configures the desktop tool environment and its login shell capture.
func ApplyHostEnv(cfg *Config, environ []string) {
	cfg.ToolEnv = ToolEnv(environ)
	cfg.LoginEnv = loginenv.Environment
}

// ToolEnv selects the process values that tools inherit when the login shell is not available.
// Provider credentials enter the model catalog through Settings.
func ToolEnv(environ []string) map[string]string {
	env := make(map[string]string)
	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		switch name {
		case "PATH", "HOME", "TMPDIR", "LANG", "USER", "SHELL":
			env[name] = value
		}
	}
	return env
}

// runReloads waits for a change or settlement. The one-shot delay groups writes
// and lets the Harness finish its turn before the idle check.
func runReloads(ctx context.Context, native *engine.Bots, sessions *session.Service) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-native.ReloadWake():
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
		// One signal can represent multiple bots. A concurrent signal can be
		// consumed here because the snapshot below includes its dirty bots.
		select {
		case <-native.ReloadWake():
		default:
		}
		var batch sync.WaitGroup
		for _, id := range native.ReadyReloads() {
			batch.Go(func() { _ = sessions.ReloadDirtyExtensions(ctx, id) })
		}
		batch.Wait()
	}
}
