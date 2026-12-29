// Package app connects business storage, native execution, HTTP, and channels.
package app

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	durableenv "github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/automation"
	"github.com/vaayne/dex/internal/background"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/channel"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/dream"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/event"
	"github.com/vaayne/dex/internal/host/loginenv"
	"github.com/vaayne/dex/internal/host/sysops"
	"github.com/vaayne/dex/internal/host/workspacelock"
	"github.com/vaayne/dex/internal/pluginhost"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/scheduler"
	"github.com/vaayne/dex/internal/server"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/settings"
	tasksvc "github.com/vaayne/dex/internal/task"
	tasktools "github.com/vaayne/dex/internal/task/tools"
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
	// Task Runner clock and interval overrides support deterministic integration tests.
	TaskRunnerNow   func() time.Time
	TaskRunnerCheck time.Duration
	// Background sets the limits of background commands; a zero field takes its default.
	Background background.Limits
	// ExecEnv overrides the Bot's Runner backend. A nil value uses the default manager.
	ExecEnv runner.Provider
	// SSHProgram replaces the ssh executable used by the SSH Runner in tests.
	SSHProgram string
	// E2BAPIURL and E2BEnvdURL replace the E2B Cloud and sandbox envd endpoints in tests.
	E2BAPIURL  string
	E2BEnvdURL string
	// Token replaces the stored installation token for the initial administrator.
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
	catalog         *engine.Catalog
	dataLock        *os.File
	db              *sql.DB
	queueDream      func(context.Context, string, string, string) error
	pluginHost      *pluginhost.Service
	envs            *runner.Manager
	accountRunners  *runner.Runners
	accountChannels *accountChannelHub
	sysops          *sysops.Manager
	handler         http.Handler
	sessions        *session.Service
	bg              *background.Manager
	jobs            *scheduler.Scheduler
	cancel          context.CancelFunc
	wg              sync.WaitGroup
}

// SetDexOARScript overrides the embedded dex-oar bundle script path for tests.
func (a *App) SetDexOARScript(path string) {
	a.chats.SetDexOARConfig(dexoar.Config{ScriptPath: path})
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
	if err := account.InitializeInstallation(ctx, conn, cfg.Token); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	if cfg.FakeModel {
		provider, err := q.GetProvider(ctx, "faux")
		if errors.Is(err, sql.ErrNoRows) {
			_, err = q.SaveAccountProvider(ctx, sqlc.SaveAccountProviderParams{
				ID: "faux", OwnerID: "owner", Name: "Faux", Api: "openai-completions",
				BaseUrl: engine.FauxProviderURL, Models: strings.Join(engine.FauxModelIDs(), ","), CreatedAt: time.Now().UnixMilli(),
			})
		} else if err == nil && (provider.OwnerID != "owner" || provider.BaseUrl != engine.FauxProviderURL) {
			err = errors.New("the configured faux provider conflicts with the model fixture")
		}
		if err != nil {
			return nil, errors.Join(err, conn.Close())
		}
	}
	machines := runner.NewAccountRunners(conn)
	envs := runner.NewManager(runner.ManagerConfig{
		DataDir: cfg.DataDir, Queries: q, DB: conn, Runners: machines,
		SSHProgram: cfg.SSHProgram, E2BAPIURL: cfg.E2BAPIURL, E2BEnvdURL: cfg.E2BEnvdURL,
	})
	catalog := engine.NewCatalog(cfg.FakeModel, session.ModelSuffixes()...)
	catalog.InitModelsDev(cfg.DataDir, cfg.ModelsDevURL, cfg.FakeModel)
	prefs := settings.New(conn, catalog, nil, envs)
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	previewAuth := cfg.RequireToken || cfg.Token != "" || !cfg.ListenAddr.IsValid()
	if err := prefs.LoadPreview(runCtx, cfg.ListenAddr, previewAuth); err != nil {
		cancel()
		return nil, errors.Join(err, envs.Close(context.WithoutCancel(ctx)), conn.Close())
	}
	chats := account.NewChats(runCtx, conn, cfg.DataDir, cfg.AccountProviderTransport, prefs)
	chats.SetRuntimeConfig(engine.Config{
		Home: cfg.Home, BaseEnv: cfg.ToolEnv, LoginEnv: cfg.LoginEnv, CLITimeout: cfg.CLITimeout, FakeModel: cfg.FakeModel, ModelsDevURL: cfg.ModelsDevURL,
	})
	changes := new(change.Broker)
	chats.SetArtifactChanges(changes)
	var notifyChannel func(string)
	sessions := session.New(conn, nil, time.Now, func(origin string) {
		if notifyChannel != nil {
			notifyChannel(origin)
		}
	}, func(sessionID int64) {
		if row, err := q.GetSession(runCtx, sessionID); err == nil {
			changes.PublishFor(row.UserID, change.TopicSessions, change.TopicBoard)
		}
	})
	sessions.Changes = changes
	sessions.SetRuntimeMaintenance(chats)
	sessions.ConfigureSessions(func(ctx context.Context, cfg session.Settings) (session.Settings, error) {
		if cfg.Provider == "" && cfg.ModelID == "" {
			return cfg, nil
		}
		if cfg.Provider == "" || cfg.ModelID == "" {
			return cfg, engine.ErrInvalidInput
		}
		chat, err := chats.For("owner")
		if err != nil {
			return cfg, err
		}
		models, err := chat.AvailableModels(ctx)
		if err != nil {
			return cfg, err
		}
		groups, err := settings.ReadAccountProviderGroups(ctx, q, "owner")
		if err != nil {
			return cfg, err
		}
		resolved, err := settings.ResolveModelChoice(groups, models, cfg.Provider, cfg.ModelID, cfg.ThinkingLevel)
		if err != nil {
			return cfg, fmt.Errorf("%w: %w", engine.ErrInvalidInput, err)
		}
		cfg.Provider = resolved
		return cfg, nil
	})
	bg := background.New(conn, time.Now, cfg.Background, session.StoreProcessWake, sessions.WakeSession)
	bg.ConfigureEnvOpener(func(ctx context.Context, botID, runnerID, cwd string, extraEnv map[string]string) (durableenv.ExecutionEnv, string, runner.Kind, func(), error) {
		handle, err := envs.Open(ctx, botID, runnerID)
		if err != nil {
			return nil, "", "", nil, err
		}
		execution, err := handle.Env(ctx, cwd, extraEnv)
		if err != nil {
			_ = handle.Close(context.WithoutCancel(ctx))
			return nil, "", "", nil, err
		}
		return execution, handle.Workspace(), handle.Kind(), func() { _ = handle.Close(context.WithoutCancel(ctx)) }, nil
	})
	if err := bg.Recover(ctx); err != nil {
		cancel()
		_ = envs.Close(context.WithoutCancel(ctx))
		return nil, errors.Join(err, chats.Close(context.WithoutCancel(ctx)), conn.Close())
	}
	sessions.ConfigureBackground(bg)
	sessions.ConfigureAccountArtifacts(func(user string) (*artifact.Service, error) {
		chat, err := chats.For(user)
		if err != nil {
			return nil, err
		}
		return chat.Artifacts(), nil
	})
	machines.OnOnline(func(id string) {
		envs.Docker().Reconcile(runCtx, id)
		chats.MarkRestorable(runCtx, id)
		sessions.RetryNow()
		chats.NotifyRunnerOnline()
		if row, err := q.GetRunner(runCtx, id); err == nil {
			changes.PublishFor(row.OwnerID, change.TopicSessions, change.TopicBoard)
		}
	})
	machines.OnOffline(func(id string) {
		if row, err := q.GetRunner(runCtx, id); err == nil {
			changes.PublishFor(row.OwnerID, change.TopicSessions, change.TopicBoard)
		}
	})
	automations := automation.New(q, sessions, time.Now)
	automations.Changes = changes
	automations.ConfigureProbe(func(ctx context.Context, bot, id string) error {
		handle, err := envs.Open(ctx, bot, id)
		if err != nil {
			return err
		}
		return handle.Close(context.WithoutCancel(ctx))
	})
	tasks := tasksvc.New(conn, sessions.WakeSession)
	tasks.ConfigureDocker(envs.Docker())
	envs.Docker().SetTaskRunnerWake(sessions.WakeSession)
	tasks.SetOnChange(func(user string) { changes.PublishFor(user, change.TopicBoard) })
	tasks.SetDeliveryAuthorization(account.PinTaskDelivery)
	sessions.ConfigureTasks(tasks)
	sessions.ConfigureAccountTasks(session.AccountTaskExecution{
		ToolSource:   account.TaskToolSource,
		Check:        account.CheckTaskDelivery,
		CheckSession: account.CheckSession,
		Submit: func(ctx context.Context, delivery sqlc.Session, input engine.Input) (*engine.Submission, error) {
			chat, err := chats.For(delivery.UserID)
			if err != nil {
				return nil, err
			}
			return chat.SubmitTaskDelivery(ctx, delivery, input)
		},
		SubmitSession: func(ctx context.Context, conv sqlc.Session, input engine.Input) (*engine.Submission, error) {
			chat, err := chats.For(conv.UserID)
			if err != nil {
				return nil, err
			}
			return chat.SubmitSession(ctx, conv, input)
		},
		Stop: func(ctx context.Context, delivery sqlc.Session) error {
			chat, err := chats.For(delivery.UserID)
			if err != nil {
				return err
			}
			return chat.StopTaskDelivery(ctx, delivery)
		},
		Clear: func(ctx context.Context, conv sqlc.Session, requestID, handoff string) error {
			chat, err := chats.For(conv.UserID)
			if err != nil {
				return err
			}
			return chat.ClearSession(ctx, conv.BotID, conv.ID, requestID, handoff)
		},
		Compact: func(ctx context.Context, conv sqlc.Session, instructions, requestID string, check func(context.Context) error) error {
			chat, err := chats.For(conv.UserID)
			if err != nil {
				return err
			}
			return chat.CompactSessionChecked(ctx, conv.BotID, conv.ID, instructions, requestID, check)
		},
		Continue: func(ctx context.Context, conv sqlc.Session, requestID string, changed func()) error {
			chat, err := chats.For(conv.UserID)
			if err != nil {
				return err
			}
			return chat.ContinueSession(ctx, conv.BotID, conv.ID, requestID, changed)
		},
		Withdraw: func(ctx context.Context, conv sqlc.Session, requestID string) (engine.Withdrawal, error) {
			chat, err := chats.For(conv.UserID)
			if err != nil {
				return engine.NotAdmitted, err
			}
			return chat.WithdrawExecutionInput(ctx, conv, requestID)
		},
		Activity: func(ctx context.Context, user string, refs []engine.Ref) map[engine.Ref]engine.Activity {
			chat, err := chats.For(user)
			if err != nil {
				return nil
			}
			return chat.Activity(ctx, refs)
		},
		MaskVault: func(ctx context.Context, conv sqlc.Session, text string) (string, error) {
			chat, err := chats.For(conv.UserID)
			if err != nil {
				return "", err
			}
			return chat.MaskVault(ctx, conv.BotID, text)
		},
		Fork: func(ctx context.Context, conv sqlc.Session, entryID int64, before bool, move func(string) (engine.Move, error)) (engine.Ref, bool, error) {
			chat, err := chats.For(conv.UserID)
			if err != nil {
				return engine.Ref{}, false, err
			}
			return chat.ForkExecution(ctx, conv, entryID, before, move)
		},
		FollowCLI: func(ctx context.Context, conv sqlc.Session, id string) (*engine.Submission, error) {
			chat, err := chats.For(conv.UserID)
			if err != nil {
				return nil, err
			}
			return chat.FollowDispatchedCLI(ctx, conv, id)
		},
		Recover: func(ctx context.Context, user string, refs []engine.Ref, withdrawals ...engine.RecoveryWithdrawal) error {
			chat, err := chats.For(user)
			if err != nil {
				return err
			}
			return chat.Recover(ctx, refs, withdrawals...)
		},
		RecoveryOutcome: func(ctx context.Context, conv sqlc.Session, requestID string) (engine.Recovered, error) {
			chat, err := chats.For(conv.UserID)
			if err != nil {
				return engine.Recovered{}, err
			}
			return chat.RecoveryOutcome(ctx, conv, requestID)
		},
		Denied: account.ErrDenied,
	})
	automationExecution := &session.AccountAutomationExecution{
		Pin: account.PinAutomation, Check: account.CheckAutomationRun, Host: account.CheckAutomationHost, CanNotify: account.CanNotifyAutomation, Denied: account.ErrDenied,
		ShapeAttachment: shapeChannelAttachment,
		Artifacts: func(user string) (*artifact.Service, error) {
			chat, err := chats.For(user)
			if err != nil {
				return nil, err
			}
			return chat.Artifacts(), nil
		},
		Project: func(ctx context.Context, user, bot, runnerID, path string) (string, error) {
			chat, err := chats.For(user)
			if err != nil {
				return "", err
			}
			if runnerID == "" {
				b, err := q.GetBot(ctx, bot)
				if err != nil {
					return "", err
				}
				runnerID = b.RunnerID
			}
			if runnerID == "" || runnerID == runner.LocalID {
				return chat.LocalBotProject(ctx, bot, path)
			}
			saved, err := q.GetRunner(ctx, runnerID)
			if err != nil {
				return "", err
			}
			if saved.OwnerID != user || (saved.Kind != string(runner.KindSSH) && saved.Kind != string(runner.KindE2B)) {
				return "", account.ErrDenied
			}
			handle, err := envs.Open(ctx, bot, runnerID)
			if err != nil {
				return "", err
			}
			defer func() { _ = handle.Close(context.WithoutCancel(ctx)) }()
			return runner.ResolveProjectPath(ctx, handle, path)
		},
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
		return nil, errors.Join(err, envs.Close(context.WithoutCancel(ctx)), conn.Close())
	}
	chats.SetIntegrationVault(secrets, cfg.AccountMCPTransport)
	chats.SetAutomationTools(automation.NewToolService(conn, automations, sessions.WakeSession))
	chats.SetHostRunners(envs)
	botSvc := bot.New(q, conn, new(sync.Mutex), func(ctx context.Context, provider, modelID, _ string) (string, error) {
		if provider == "" && modelID == "" {
			return "", nil
		}
		if provider == "" || modelID == "" {
			return "", bot.ErrInvalid
		}
		if err := account.CheckModel(ctx, q, "owner", "default", engine.ModelRef{Provider: provider, ModelID: modelID}); err != nil {
			return "", fmt.Errorf("%w: %w", bot.ErrInvalid, err)
		}
		return provider, nil
	})
	botSvc.Changes = changes
	botSvc.ResolvePath = func(ctx context.Context, botID, runnerID, path string) (string, error) {
		if path == "" {
			return "", nil
		}
		handle, err := envs.Open(runner.OwnerWorkdir(ctx, botID, runnerID), botID, runnerID)
		if err != nil {
			return "", err
		}
		defer func() { _ = handle.Close(context.WithoutCancel(ctx)) }()
		return runner.ResolveProjectPath(ctx, handle, path)
	}
	chats.SetBotTools(&bot.Tools{
		Bots:     botSvc,
		Sessions: sessions,
		Extensions: func(ctx context.Context, botID string) (engine.ExtensionInfo, error) {
			chat, err := chats.For("owner")
			if err != nil {
				return engine.ExtensionInfo{}, err
			}
			return chat.ExtensionInfo(ctx, botID)
		},
	})
	chats.SetTurnOffline(sessions.SetAccountTurnOffline)
	sessions.ConfigureAccountWeb(session.AccountWebExecution{
		Check: account.CheckWeb, LegacyPin: account.PinLegacyMonitor,
		Submit: func(ctx context.Context, conv sqlc.Session, input engine.Input) (*engine.Submission, error) {
			chat, err := chats.For(conv.UserID)
			if err != nil {
				return nil, err
			}
			return chat.SubmitWeb(ctx, conv, input)
		},
		CheckHostMonitor: account.CheckHostMonitor,
		RunnerOffline: func(ctx context.Context, botID, runnerID string) bool {
			return envs.Status(ctx, botID, runnerID) == "offline"
		},
		CheckCLIProviders: func(ctx context.Context, conv sqlc.Session, options engine.Options, createdAt int64) error {
			chat, err := chats.For(conv.UserID)
			if err != nil {
				return err
			}
			return chat.CheckCLIProviders(ctx, conv, options, createdAt)
		},
		RunHostMonitor: func(ctx context.Context, conv sqlc.Session, grant session.AccountWebGrant, command string, vars map[string]string, all bool, verify func(context.Context) error) (string, bool, error) {
			chat, err := chats.For(conv.UserID)
			if err != nil {
				return "", false, err
			}
			return chat.RunHostMonitor(ctx, conv, grant, secrets, command, vars, all, verify)
		},
	})
	eventHost, err := pluginhost.NewAccountEvents(ctx, conn, events, secrets, cfg.DataDir, cfg.BuiltinPlugins, cfg.PluginHTTPClient, eventAuthorization)
	if err != nil {
		cancel()
		return nil, errors.Join(err, envs.Close(context.WithoutCancel(ctx)), conn.Close())
	}
	eventHost.ConfigureTools(taskTools, func(botID string) {
		chats.MarkBotStale(botID, "plugin tools")
	})
	if err := eventHost.StartSources(runCtx); err != nil {
		cancel()
		_ = envs.Close(context.WithoutCancel(ctx))
		return nil, errors.Join(err, eventHost.Close(), conn.Close())
	}
	chats.SetPluginTools(eventHost.ToolExtensions)
	chats.SetHostTools(func(runtime string, tools engine.CLITools, authorize func(context.Context, engine.TaskContext) error) *engine.Extension {
		return pluginManagementExtension(engine.ExtensionRuntime{BotID: runtime, CLITools: tools}, eventHost, authorize)
	})
	accountMCP, err := engine.NewCLIMCP(runCtx, cfg.CLIMCPURL)
	if err != nil {
		cancel()
		_ = envs.Close(context.WithoutCancel(ctx))
		return nil, errors.Join(err, eventHost.Close(), conn.Close())
	}
	chats.SetCLI(machines, accountMCP)
	chats.SetDexOARConfig(dexoar.Config{ScriptPath: cfg.DexOARScript})
	channelHub := newAccountChannelHub(runCtx, conn, cfg, sessions, chats, changes, secrets)
	botSvc.RunningChannelCount = channelHub.runningCount
	notifyChannel = channelHub.notifyPeer
	bindSessionChannels(sessions)
	automationExecution.Notify = channelHub.notifyAutomation
	sessions.ReclaimBotDeletion = func(ctx context.Context, deleted db.DeletedBot) {
		channelHub.stopBot(deleted.BotID) //nolint:contextcheck // Channel runtimes use the app lifetime.
		chats.CloseBot(ctx, deleted.BotID)
		reconcileBotDeletion(ctx, cfg.DataDir, q, envs, channelHub.pairing, deleted)
	}
	sessions.StartBotDeletion = func(ctx context.Context, deleted db.DeletedBot, _ *engine.DeleteLease, finish func()) bool {
		if cfg.afterBotDeleteCommit != nil {
			cfg.afterBotDeleteCommit(ctx)
		}
		go func() {
			defer finish()
			sessions.ReclaimBotDeletion(runCtx, deleted)
		}()
		return true
	}
	system := sysops.New(sysops.Config{
		DB:                 conn,
		DataDir:            cfg.DataDir,
		Version:            cfg.Version,
		Executable:         cfg.Executable,
		ReleaseBase:        cfg.ReleaseBase,
		Logs:               cmp.Or(cfg.Logs, sysops.NewLogBuffer(0)),
		AcquireMaintenance: sessions.AcquireMaintenance,
		ReleaseMaintenance: sessions.ReleaseMaintenance,
		RequestRestart:     cfg.RequestRestart,
		IsBusyErr:          func(err error) bool { return errors.Is(err, session.ErrMaintenanceBusy) },
		WaitInterval:       cfg.SystemWaitInterval,
		WaitTimeout:        cfg.SystemWaitTimeout,
		RestartDelay:       cfg.SystemRestartDelay,
	})
	apiHandler := server.New(server.Config{
		WebHandler: cfg.WebHandler,
		System:     system,
		AccountDB:  conn, AccountChat: chats.For, AccountProviderTransport: cfg.AccountProviderTransport, AccountVault: secrets, Settings: prefs, Tasks: tasks, Sessions: sessions,
		Automations: automations, Changes: changes, Version: cfg.Version, Events: events, PluginHost: eventHost,
		Runners: machines, Envs: envs, CLIMCP: accountMCP, DataDir: cfg.DataDir, ReleaseBase: cfg.ReleaseBase,
		SSHHome: cfg.Home,
		Pairing: channelHub.pairing, Feishu: channelHub.feishu, Wechat: channelHub.wechat, Telegram: channelHub.telegram,
		RunningChannelCount: channelHub.runningCount,
		ChannelWebhooks:     http.HandlerFunc(channelHub.webhook),
		RunnerChanged:       chats.MarkRunnerChanged,
		SkillCatalogURL:     cfg.SkillCatalogURL, McpRegistryURL: cfg.McpRegistryURL,
	})
	jobs := scheduler.New()
	if err := jobs.Every("bot-deletions", cmp.Or(cfg.botDeletionRetry, time.Minute), func(ctx context.Context) {
		reconcilePendingBotDeletions(ctx, q, sessions)
	}); err != nil {
		cancel()
		jobs.Close()
		_ = envs.Close(context.WithoutCancel(ctx))
		return nil, errors.Join(err, eventHost.Close(), conn.Close())
	}
	taskRunnerNow := cfg.TaskRunnerNow
	if taskRunnerNow == nil {
		taskRunnerNow = time.Now
	}
	if err := jobs.Every("task-runner-reaping", cmp.Or(cfg.TaskRunnerCheck, time.Minute), func(ctx context.Context) {
		if err := envs.Docker().ReapTaskRunners(ctx, taskRunnerNow()); err != nil && ctx.Err() == nil {
			slog.Warn("reap task runners", "err", err)
		}
	}); err != nil {
		cancel()
		jobs.Close()
		_ = envs.Close(context.WithoutCancel(ctx))
		return nil, errors.Join(err, eventHost.Close(), conn.Close())
	}
	dreamEvery := cmp.Or(cfg.DreamEvery, 24*time.Hour)
	queueDream := func(ctx context.Context, bot, id, content string) error {
		row, err := q.GetBot(ctx, bot)
		if err != nil {
			return err
		}
		chat, err := chats.For(row.OwnerID)
		if err != nil {
			return err
		}
		return sessions.QueueAccountDream(ctx, bot, id, content, chat.PinDream)
	}
	dreamer := dream.New(q, queueDream, dreamEvery, time.Now)
	if err := jobs.Every("dream", min(dreamEvery, time.Hour), dreamer.Check); err != nil {
		cancel()
		jobs.Close()
		return nil, errors.Join(err, envs.Close(context.WithoutCancel(ctx)), eventHost.Close(), conn.Close())
	}
	if err := jobs.Every("telegram-manager", time.Second, channelHub.telegram.ManagerPoll()); err != nil {
		cancel()
		jobs.Close()
		_ = envs.Close(context.WithoutCancel(ctx))
		return nil, errors.Join(err, eventHost.Close(), conn.Close())
	}
	if err := jobs.Every("plugin-polls", cmp.Or(cfg.PluginPollCheck, pluginhost.PollCheck), eventHost.PollDue); err != nil {
		cancel()
		jobs.Close()
		_ = envs.Close(context.WithoutCancel(ctx))
		return nil, errors.Join(err, eventHost.Close(), conn.Close())
	}
	if err := jobs.Every("task-due-checks", cmp.Or(cfg.AutomationCheck, time.Minute), func(ctx context.Context) {
		if err := tasks.ReconcileDue(ctx, time.Now()); err != nil && ctx.Err() == nil {
			slog.Error("reconcile account Tasks", "err", err)
		}
	}); err != nil {
		cancel()
		jobs.Close()
		_ = envs.Close(context.WithoutCancel(ctx))
		return nil, errors.Join(err, eventHost.Close(), conn.Close())
	}
	if err := jobs.Every("channel-webhook-prune", time.Hour, func(ctx context.Context) {
		cutoff := time.Now().Add(-(channel.WebhookRetention + channel.WebhookFutureSkew)).UnixMilli()
		if err := q.PruneHandledChannelWebhooks(ctx, cutoff); err != nil && ctx.Err() == nil {
			slog.Warn("prune handled channel webhooks", "err", err)
		}
	}); err != nil {
		cancel()
		jobs.Close()
		_ = envs.Close(context.WithoutCancel(ctx))
		return nil, errors.Join(err, eventHost.Close(), conn.Close())
	}
	if err := jobs.Every("automations", cmp.Or(cfg.AutomationCheck, time.Minute), func(ctx context.Context) {
		if err := automations.Check(ctx); err != nil && ctx.Err() == nil {
			slog.Error("dispatch account Automations", "err", err)
		}
	}); err != nil {
		cancel()
		jobs.Close()
		_ = envs.Close(context.WithoutCancel(ctx))
		return nil, errors.Join(err, eventHost.Close(), conn.Close())
	}
	if err := jobs.Every("event-sorting", time.Second, func(ctx context.Context) {
		if err := sessions.FireDueEventSessions(ctx); err != nil && ctx.Err() == nil {
			slog.Error("dispatch account Event batches", "err", err)
		}
		if err := sessions.FireDueMonitors(ctx); err != nil && ctx.Err() == nil {
			slog.Error("dispatch account Monitors", "err", err)
		}
	}); err != nil {
		cancel()
		jobs.Close()
		_ = envs.Close(context.WithoutCancel(ctx))
		return nil, errors.Join(err, eventHost.Close(), conn.Close())
	}
	// Complete the upgrade of the installation's existing Artifact store before serving requests.
	if err := sessions.RecoverSessions(ctx); err != nil {
		cancel()
		channelHub.close() //nolint:contextcheck // Shutdown joins the app lifetime.
		jobs.Close()
		_ = envs.Close(context.WithoutCancel(ctx))
		return nil, errors.Join(err, chats.Close(context.WithoutCancel(ctx)), eventHost.Close(), conn.Close())
	}
	ownerChat, err := chats.For("owner")
	if err == nil {
		err = ownerChat.StartupCatalog(runCtx)
	}
	if err == nil {
		err = channelHub.telegram.LoadManager(ctx)
	}
	if err == nil {
		err = channelHub.restore() //nolint:contextcheck // Channel transports use the app lifetime.
	}
	if err != nil {
		cancel()
		channelHub.close() //nolint:contextcheck // Shutdown joins the app lifetime.
		jobs.Close()
		_ = envs.Close(context.WithoutCancel(ctx))
		return nil, errors.Join(err, chats.Close(context.WithoutCancel(ctx)), eventHost.Close(), conn.Close())
	}
	app := &App{queueDream: queueDream, dataLock: lock, db: conn, chats: chats, catalog: catalog, envs: envs, accountRunners: machines, accountChannels: channelHub, pluginHost: eventHost, sysops: system, jobs: jobs, cancel: cancel, handler: apiHandler, sessions: sessions, bg: bg}
	app.wg.Go(func() { catalog.SyncModelsDev(runCtx) })
	app.wg.Go(func() { ownerChat.SyncModelsDev(runCtx) })
	app.wg.Go(func() { sessions.Run(runCtx) })
	jobs.Start(runCtx)
	return app, nil
}

// Handler serves the API and the web UI.
func (a *App) Handler() http.Handler { return a.handler }

// EmbeddedHandler serves the trusted, in-process native workspace.
func (a *App) EmbeddedHandler(next http.Handler) http.Handler {
	return server.EmbeddedHandler(next, a.db)
}

// Cancel stops background operations and CLI grants without closing their resources.
// Call Close after active requests return.
func (a *App) Cancel() { a.cancel() }

// Close stops business services, closes native execution, and closes business storage.
func (a *App) Close() error {
	a.sysops.Close()
	a.Cancel()
	if a.bg != nil {
		a.bg.Close()
	}
	a.accountChannels.close()
	envsErr := a.envs.Close(context.Background())
	a.jobs.Close()
	a.wg.Wait()
	var catalogErr error
	if a.catalog != nil {
		catalogErr = a.catalog.Close()
	}
	return errors.Join(envsErr, catalogErr, a.chats.Close(context.Background()), a.pluginHost.Close(), a.db.Close(), workspacelock.Release(a.dataLock))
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
