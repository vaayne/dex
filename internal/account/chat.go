package account

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/automation"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/channel/pairing"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/privatepath"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/settings"
	tasktools "github.com/vaayne/dex/internal/task/tools"
	"github.com/vaayne/dex/internal/upload"
	"github.com/vaayne/dex/internal/vault"
)

// Chat owns a single user's catalog, memory root and open Harnesses.
type Chat struct {
	mu             sync.Mutex
	integrationMu  sync.Mutex
	user           string
	dir            string
	root           string
	db             *sql.DB
	q              *sqlc.Queries
	bots           *engine.Bots
	artifacts      *artifact.Service
	vault          *vault.Store
	machines       *runner.Runners
	hostEnvs       *runner.Manager
	fakeModel      bool
	cliMCP         *engine.CLIMCP
	cliChanges     *change.Broker
	reloadCancel   context.CancelFunc
	reloadDone     chan struct{}
	cliRuntime     sync.Map // engine.Ref to the authorization of its active CLI handle
	e2bMu          sync.Mutex
	e2bOverrides   map[string]runner.Handle
	turnOffline    func(sessionID int64, waiting bool)
	runnerOnlineCh func() <-chan struct{}
	botRuntimes    sync.Map // botID -> runtimeID
}

func OpenChat(conn *sql.DB, root, user string) (*Chat, error) {
	return openChat(conn, root, user, providerHTTP)
}

func openChat(conn *sql.DB, root, user string, transport http.RoundTripper) (*Chat, error) {
	return openChatWithCLI(context.Background(), conn, root, user, transport, nil, nil, nil, nil, nil, nil, nil, engine.Config{})
}

func openChatWithCLI(ctx context.Context, conn *sql.DB, root, user string, transport http.RoundTripper, prefs *settings.Service, tasks *tasktools.Service, events *session.Service, integrations *chatIntegrations, machines *runner.Runners, cliMCP *engine.CLIMCP, changes *change.Broker, runtime engine.Config) (*Chat, error) {
	if !filepath.IsLocal(user) || filepath.Base(user) != user || user == "." {
		return nil, ErrDenied
	}
	dir := root
	if user != "owner" {
		base, err := os.OpenRoot(root)
		if err != nil {
			return nil, err
		}
		err = privatepath.CheckDir(base, "users", user)
		_ = base.Close()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, errors.Join(ErrDenied, err)
		}
		dir = filepath.Join(root, "users", user)
	}
	q := sqlc.New(conn)
	if prefs == nil {
		prefs = settings.New(conn, nil, nil, nil)
	}
	c := &Chat{user: user, dir: dir, root: root, db: conn, q: q, machines: machines, cliMCP: cliMCP, cliChanges: changes, fakeModel: runtime.FakeModel}
	c.artifacts = artifact.New(dir, c.readArtifactUpload)
	c.artifacts.ChangeUser = user
	if err := c.artifacts.Start(); err != nil {
		return nil, errors.Join(err, c.artifacts.Close())
	}
	home := runtime.Home
	if user != "owner" {
		home = cmp.Or(home, filepath.Join(dir, "home"))
	}
	cfg := engine.Config{DataDir: dir, Home: home,
		BaseEnv: runtime.BaseEnv, LoginEnv: runtime.LoginEnv, CLITimeout: runtime.CLITimeout,
		FakeModel: runtime.FakeModel, FakeInputSuffixes: session.ModelSuffixes(),
		ChatClient: func(ctx context.Context, runtime string, model engine.ModelRef, grant string) *http.Client {
			var auth chatAuthorization
			if err := json.Unmarshal([]byte(grant), &auth); err != nil {
				return nil
			}
			if auth.CLI != nil {
				if model == (engine.ModelRef{}) || model == auth.CLI.Model {
					if _, err := auth.CLI.provider(ctx, q, user, runtime); err == nil {
						return &http.Client{Transport: transport}
					}
				}
				return nil
			}
			primary := providerTransport{q: q, user: user, runtimeID: runtime, model: auth.Primary.Model, grant: auth.Primary.Version, base: transport, runner: auth.Runner, taskAttention: auth.TaskAttention}
			if model == (engine.ModelRef{}) {
				model = auth.Primary.Model
			}
			switch model {
			case auth.Primary.Model:
				if _, err := primary.authorize(ctx); err == nil {
					return primary.client()
				}
			case auth.Fallback.Model:
				backup := providerTransport{q: q, user: user, runtimeID: runtime, model: model, grant: auth.Fallback.Version, base: transport, primary: &primary}
				if _, err := backup.authorize(ctx); err == nil {
					return backup.client()
				}
			}
			return nil
		},
		ContextWindow: func(ctx context.Context, runtimeID string) int {
			if b, err := q.GetBot(ctx, runtimeID); err == nil && b.OwnerID == user && b.ContextWindow.Valid {
				return int(b.ContextWindow.Int64)
			}
			prefs, err := q.GetAccountPreferences(ctx, user)
			if err != nil {
				return 0
			}
			return int(prefs.ContextWindow.Int64)
		},
		SessionRunner: func(ctx context.Context, ref engine.Ref) (string, error) {
			s, err := q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
				RuntimeID: ref.BotID, ExecutionID: sql.NullInt64{Int64: ref.ID, Valid: true},
			})
			if errors.Is(err, sql.ErrNoRows) {
				return "", nil
			}
			if err != nil {
				return "", err
			}
			return s.RunnerID, nil
		},
		InputExtensions: func(input engine.Input) engine.ExtensionEdit {
			if input.Origin == "dream" {
				return engine.ExtensionEdit{Remove: []string{
					"dex-guide", "front-desk", "work-loop", "child-rules", "system-turn", engine.TaskDeliveryToolsExtension,
					"artifact-tools", "automations", "automation-check", "automation-reporting", "tasks", "event-tools", "ask-user",
					"channel-read", "channel-manage", "account-integrations", "account-mcp", "uploads", "plugin-management", "previews", "monitors",
					"outbox", "child-outbox", "sessions", "session-read", "mcp-servers", "bots", "bot-manage",
				}}
			}
			edit := engine.ExtensionEdit{
				Remove:  []string{"dream-message", "automation-check"},
				Plugins: !strings.HasPrefix(input.Origin, "event"),
			}
			if input.Origin != "web" {
				edit.Remove = append(edit.Remove, "plugin-management")
			}
			if input.Origin != "web" && input.Origin != "automation" {
				edit.Remove = append(edit.Remove, "previews")
			}
			if input.TaskDelivery {
				edit.Add = append(edit.Add, engine.TaskDeliveryToolsExtension)
			}
			if input.FrontDesk && !input.Child {
				edit.Remove = append(edit.Remove, "work-loop")
				edit.Add = append(edit.Add, "front-desk")
			} else {
				edit.Remove = append(edit.Remove, "front-desk")
			}
			switch {
			case input.Child:
				edit.Remove = append(edit.Remove, "work-loop", "front-desk")
				edit.Add = append(edit.Add, "child-rules", "child-outbox")
			case input.ReportToMain:
				edit.Remove = append(edit.Remove, "child-rules")
				edit.Add = append(edit.Add, "child-outbox")
			default:
				edit.Remove = append(edit.Remove, "child-rules", "child-outbox")
			}
			return edit
		},
		AccountCLITools: func(runtime string, cli engine.CLITools) []*engine.Extension {
			prompts := prefs.AccountPromptTools(runtime, cli, func(ctx context.Context, q *sqlc.Queries, call engine.TaskContext) (string, error) {
				return accountPromptUser(ctx, q, user, call)
			})
			extensions := []*engine.Extension{
				prompts,
				engine.AccountRunnerTools(runtime, cli, c.openHostExecutionForRunner),
				session.AccountArtifactExtension(runtime, cli, c.artifactTools()),
				session.AccountCheckExtension(runtime, cli, c.reportAutomation),
			}
			if tasks != nil {
				extensions = append(extensions, tasktools.AccountTaskExtension(runtime, cli, tasks.WithArtifacts(c.artifacts).Handlers()))
			}
			if events != nil {
				extensions = append(extensions, events.AccountEventExtension(runtime, cli), session.AccountQuestionExtension(runtime, cli, events.ToolAskUser))
			}
			if machines != nil && prefs.Previews != nil {
				extensions = append(extensions, prefs.AccountPreviewTools(user, runtime, cli, c.previewRunner))
			}
			if integrations != nil && integrations.hostTools != nil {
				extensions = append(extensions, integrations.hostTools(runtime, cli, func(ctx context.Context, call engine.TaskContext) error {
					if call.AccountOrigin != "web" {
						return ErrDenied
					}
					if _, err := accountAdminEpoch(ctx, q, user); err != nil {
						return err
					}
					return accountToolUser(ctx, q, user, call)
				}))
			}
			if integrations != nil && integrations.automations != nil {
				tools := integrations.automations.ForAccount(user, TaskToolSource)
				extensions = append(extensions, automation.ToolExtension(runtime, cli, automation.ToolHandlers{
					List: tools.List, Get: tools.Get, Create: tools.Create, Update: tools.Update, Run: tools.Run,
				}))
			}
			if integrations != nil && integrations.botTools != nil {
				handlers := integrations.botTools.Handlers()
				extensions = append(extensions,
					bot.AccountReadExtension(runtime, cli, handlers),
					bot.AccountManageExtension(runtime, cli, handlers),
				)
			}
			if events != nil {
				extensions = append(extensions, prefs.AccountProviderTools(runtime, cli, events, func(ctx context.Context) (settings.Settings, error) {
					models, err := c.AvailableModels(ctx)
					if err != nil {
						return settings.Settings{}, err
					}
					return prefs.AccountSettings(ctx, user, models)
				}))
				sessionHandlers := session.Handlers{
					Sessions: session.Tools{
						Update: events.ToolSessionUpdate,
						New:    events.ToolSessionNew, Send: events.ToolSessionSend,
						Stop: events.ToolSessionStop, Compact: events.ToolSessionCompact,
						Fork: events.ToolSessionFork, List: events.ToolSessionList,
						Read: events.ToolSessionRead, Search: events.ToolSessionSearch,
					},
					Runners: func(ctx context.Context, call engine.TaskContext) ([]engine.RunnerInfo, error) {
						return prefs.SessionRunners(ctx, call.BotID)
					},
				}
				outbox := session.OutboxTools{
					NotifyUser:   events.ToolNotify,
					ReportParent: events.ToolReportParent,
				}
				extensions = append(extensions,
					session.FrontDeskExtension(cli),
					session.OutboxExtension(runtime, cli, outbox),
					session.ChildOutboxExtension(runtime, cli, outbox),
					session.ChildExtension(cli),
					session.Extension(runtime, cli, sessionHandlers),
					session.ReadExtension(runtime, cli, sessionHandlers),
					session.WorkLoopExtension(cli),
					session.RoutineCheckInstructions(),
					session.GenUIExtension(),
					events.AccountMonitorExtension(runtime, cli, func(ctx context.Context, call engine.TaskContext, args session.ProcessStartArgs) (session.MonitorInfo, error) {
						return c.startHostProcess(ctx, call, args, events.ToolProcessStart)
					}),
					session.AccountDreamMessageExtension(runtime, cli, func(ctx context.Context, call engine.TaskContext, args session.DreamMessageRequest) (session.DreamMessagePage, error) {
						if _, err := dreamToolUser(ctx, q, user, call); err != nil {
							return session.DreamMessagePage{}, err
						}
						return events.ToolReadDreamMessage(ctx, call, args)
					}))
			}
			return extensions
		},
		AccountTools: func(runtimeID string) []*engine.Extension {
			ext := []*engine.Extension{engine.AccountBash(runtimeID, c.openHostExecution)}
			if integrations != nil && integrations.channels != nil {
				ext = append(ext, pairing.ChannelExtensions(runtimeID, c.accountChannelTools(integrations.channels))...)
			}
			return ext
		},
		Extensions: func(ctx context.Context, rt engine.ExtensionRuntime) engine.ExtensionSet {
			if integrations == nil || integrations.pluginTools == nil {
				return engine.ExtensionSet{}
			}
			if _, err := accountAdminEpoch(ctx, q, user); err != nil {
				return engine.ExtensionSet{}
			}
			exts, err := integrations.pluginTools(ctx, rt)
			if err != nil {
				return engine.ExtensionSet{}
			}
			return engine.ExtensionSet{Plugins: exts}
		},
		ChatFallback: func(grant string) engine.ModelRef {
			var auth chatAuthorization
			if err := json.Unmarshal([]byte(grant), &auth); err != nil {
				return engine.ModelRef{}
			}
			return auth.Fallback.Model
		},
		HideToolArguments: pairing.IsChannelTool,
	}
	if integrations != nil {
		c.vault, c.hostEnvs = integrations.vault, integrations.hostEnvs
		if integrations.hostEnvs != nil {
			if _, err := accountAdminEpoch(ctx, q, user); err == nil {
				cfg.ExecEnv = integrations.hostEnvs
			}
		}
		cfg.AccountVaultMetadata = integrations.vault.ListWorkspace
		if _, err := accountAdminEpoch(ctx, q, user); err == nil {
			cfg.AccountVaultSnapshot = integrations.vault.LoadWorkspaceWithDex
		} else {
			cfg.AccountVaultSnapshot = integrations.vault.LoadWorkspace
		}
		cfg.Vault = integrations.vault
		cfg.MCPServers = engine.NewAccountMCPStore(conn, user, integrations.mcpTransport)
	}
	if machines != nil {
		cfg.CLIRunners = machines
		cfg.CLITurn = c.runCLITurn
		cfg.AccountRemoteCLI = c.remoteOAR
	}
	bots, err := engine.New(cfg)
	if err != nil {
		return nil, errors.Join(err, c.artifacts.Close())
	}
	c.bots = bots
	aborts, err := q.ListAccountRecoveryAborts(ctx, user)
	if err != nil {
		return nil, errors.Join(err, c.Close(ctx))
	}
	refs := make([]engine.Ref, 0, len(aborts))
	for _, row := range aborts {
		refs = append(refs, engine.Ref{BotID: row.RuntimeID, ID: row.ExecutionID.Int64})
	}
	history, err := q.UnpinnedInstallationHistory(ctx, sqlc.UnpinnedInstallationHistoryParams{
		UserID: user, Reason: sql.NullString{String: ErrDenied.Error(), Valid: true},
	})
	if err != nil {
		return nil, errors.Join(err, c.Close(ctx))
	}
	var withdrawals []engine.RecoveryWithdrawal
	for _, row := range history {
		if row.ExecutionID.Valid {
			withdrawals = append(withdrawals, engine.RecoveryWithdrawal{
				Ref: engine.Ref{BotID: row.RuntimeID, ID: row.ExecutionID.Int64}, RequestID: row.ID,
			})
		}
	}
	if err := bots.Recover(ctx, refs, withdrawals...); err != nil {
		return nil, errors.Join(err, c.Close(ctx))
	}
	if machines != nil {
		// Configure private models before a transcript read can reopen the Harness
		// and resume a native task. Configured account models do not use discovery.
		if err := c.configureProviders(ctx); err != nil {
			return nil, errors.Join(err, bots.Close(ctx), c.artifacts.Close())
		}
	}
	reloads, cancel := context.WithCancel(ctx)
	c.reloadCancel, c.reloadDone = cancel, make(chan struct{})
	go c.runReloads(reloads)
	for _, row := range history {
		input := engine.Input{RequestID: row.ID, Content: row.Content}
		if err := json.Unmarshal([]byte(row.Attachments), &input.Attachments); err != nil {
			return nil, errors.Join(err, c.Close(ctx))
		}
		conv, err := q.GetSession(ctx, row.SessionID)
		if err != nil {
			return nil, errors.Join(err, c.Close(ctx))
		}
		ref, err := c.conversation(ctx, row.RuntimeID, conv)
		if err == nil {
			err = bots.RecordUnansweredInput(ctx, ref, input, row.CreatedAt, ErrDenied.Error())
		}
		if err != nil {
			return nil, errors.Join(err, c.Close(ctx))
		}
	}
	return c, nil
}

func (c *Chat) runReloads(ctx context.Context) {
	defer close(c.reloadDone)
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.bots.ReloadWake():
		}
		for _, id := range c.bots.ReadyReloads() {
			if err := c.bots.ReloadDirty(ctx, id); err == nil && c.cliChanges != nil {
				c.cliChanges.PublishFor(c.user, change.TopicBots, change.TopicBoard)
			}
		}
	}
}

func (c *Chat) Health(ctx context.Context) error {
	return c.bots.Health(ctx)
}

func (c *Chat) ResolveProviderAPIKey(ctx context.Context, key string) (string, error) {
	if _, err := c.q.AccountAdminEpoch(ctx, c.user); err != nil {
		return "", cliScopeError(err)
	}
	credentials, err := settings.HostOnePassword(ctx, c.q)
	if err != nil {
		return "", err
	}
	c.bots.SetOnePassword(credentials)
	return c.bots.ResolveProviderAPIKey(ctx, key)
}

func (c *Chat) Close(ctx context.Context) error {
	if c.reloadCancel != nil {
		c.reloadCancel()
		<-c.reloadDone
	}
	var closeErr error
	c.e2bMu.Lock()
	for k, h := range c.e2bOverrides {
		if err := h.Close(ctx); err != nil {
			closeErr = errors.Join(closeErr, err)
			continue
		}
		delete(c.e2bOverrides, k)
	}
	c.e2bMu.Unlock()
	if err := c.bots.Close(ctx); err != nil {
		return errors.Join(closeErr, err)
	}
	return errors.Join(closeErr, c.artifacts.Close())
}

// MaskVault redacts Vault secret values for the user's workspace on bot.
func (c *Chat) MaskVault(ctx context.Context, bot, text string) (string, error) {
	runtime, err := c.q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: c.user, BotID: bot})
	if errors.Is(err, sql.ErrNoRows) {
		return text, nil
	}
	if err != nil {
		return "", err
	}
	return c.bots.MaskVault(ctx, runtime, text)
}

// Activity returns live hints for the user's existing sessions.
func (c *Chat) Activity(ctx context.Context, sessions []engine.Ref) map[engine.Ref]engine.Activity {
	runtimes := make(map[string]string)
	byRuntime := make(map[engine.Ref]engine.Ref, len(sessions))
	refs := make([]engine.Ref, 0, len(sessions))
	for _, s := range sessions {
		runtime, ok := runtimes[s.BotID]
		if !ok {
			runtime, _ = c.q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: c.user, BotID: s.BotID})
			runtimes[s.BotID] = runtime
		}
		if runtime != "" {
			ref := engine.Ref{BotID: runtime, ID: s.ID}
			refs = append(refs, ref)
			byRuntime[ref] = s
		}
	}
	out := make(map[engine.Ref]engine.Activity)
	for ref, activity := range c.bots.Activity(refs) {
		out[byRuntime[ref]] = activity
	}
	return out
}

func (c *Chat) History(ctx context.Context, bot string, before int64, limit int) (engine.History, error) {
	return c.SessionHistory(ctx, bot, 0, before, limit)
}

func (c *Chat) SessionHistory(ctx context.Context, bot string, sessionID, before int64, limit int) (engine.History, error) {
	runtime, err := c.q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: c.user, BotID: bot})
	if err != nil {
		return engine.History{}, err
	}
	s, err := c.readSession(ctx, bot, sessionID)
	if errors.Is(err, sql.ErrNoRows) && sessionID == 0 || err == nil && !s.ExecutionID.Valid {
		return engine.History{Items: []engine.Item{}}, nil
	}
	if err != nil {
		return engine.History{}, err
	}
	return c.bots.History(ctx, engine.Ref{BotID: runtime, ID: s.ExecutionID.Int64}, before, limit)
}

// The durable receipt contains authorization versions only. It never contains an API key.
type chatModelGrant struct {
	Model   engine.ModelRef
	Version string
}

type chatAuthorization struct {
	Primary               chatModelGrant
	Fallback              chatModelGrant
	Runner                runnerGrant       `json:",omitzero"`
	CLI                   *cliAuthorization `json:",omitempty"`
	TaskAttention         string            `json:",omitempty"`
	AutomationDestination string            `json:",omitempty"`
}

func chatSource(runtime string, s sqlc.Session) string {
	return fmt.Sprintf("dex:%s/chat/%d", runtime, s.ID)
}

func isWebSource(runtime string, s sqlc.Session, source string) bool {
	return source == chatSource(runtime, s) || source == "dex:"+runtime+"/"+s.ChannelKey
}

func accountPromptUser(ctx context.Context, q *sqlc.Queries, user string, call engine.TaskContext) (string, error) {
	s, err := q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
		RuntimeID: call.BotID, ExecutionID: sql.NullInt64{Int64: call.ConversationID, Valid: true},
	})
	if err != nil {
		return "", err
	}
	if call.AccountOrigin == "dream" {
		return dreamToolUser(ctx, q, user, call)
	}
	if s.UserID != user || s.AbortPending != 0 {
		return "", ErrDenied
	}
	if call.AccountOrigin == "web" && !isWebSource(call.BotID, s, call.AccountSource) {
		return "", ErrDenied
	}
	if err := authorizeChatModel(ctx, q, user, call.BotID, call.AccountModel, call.AccountGrant); err != nil {
		return "", err
	}
	if call.SourceRequestID != "" {
		subID := session.AccountWebReceiptID(user, s.ID, call.SourceRequestID)
		source, subErr := q.GetSubmission(ctx, subID)
		if errors.Is(subErr, sql.ErrNoRows) {
			source, subErr = q.GetSubmission(ctx, call.SourceRequestID)
		}
		if subErr == nil {
			if err := session.CheckToolWrite(ctx, q, s, source); err != nil {
				return "", err
			}
		}
	}
	return user, nil
}

func accountToolUser(ctx context.Context, q *sqlc.Queries, user string, call engine.TaskContext) error {
	s, err := q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
		RuntimeID: call.BotID, ExecutionID: sql.NullInt64{Int64: call.ConversationID, Valid: true},
	})
	if err != nil {
		return err
	}
	if call.AccountOrigin == "dream" {
		_, err := dreamToolUser(ctx, q, user, call)
		return err
	}
	if s.UserID != user || s.AbortPending != 0 {
		return ErrDenied
	}
	if call.AccountOrigin == "web" {
		if !isWebSource(call.BotID, s, call.AccountSource) {
			return ErrDenied
		}
		personal, err := q.IsPersonalAccountSession(ctx, sqlc.IsPersonalAccountSessionParams{SessionID: s.ID, UserID: user})
		if err != nil {
			return err
		}
		if !personal {
			return ErrDenied
		}
	}
	return authorizeChatModel(ctx, q, user, call.BotID, call.AccountModel, call.AccountGrant)
}

func authorizeChatModel(ctx context.Context, q *sqlc.Queries, user, runtime string, model engine.ModelRef, receipt string) error {
	var grant chatAuthorization
	if err := json.Unmarshal([]byte(receipt), &grant); err != nil {
		return ErrDenied
	}
	if grant.CLI != nil {
		if model != grant.CLI.Model {
			return ErrDenied
		}
		_, err := grant.CLI.provider(ctx, q, user, runtime)
		return err
	}
	primary := providerTransport{q: q, user: user, runtimeID: runtime, model: grant.Primary.Model, grant: grant.Primary.Version, runner: grant.Runner, taskAttention: grant.TaskAttention}
	source := primary
	switch model {
	case grant.Primary.Model:
	case grant.Fallback.Model:
		if grant.Fallback.Version == "" {
			return ErrDenied
		}
		source = providerTransport{q: q, user: user, runtimeID: runtime, model: grant.Fallback.Model, grant: grant.Fallback.Version, primary: &primary}
	default:
		return ErrDenied
	}
	_, err := source.authorize(ctx)
	return err
}

func httpAccountAllowsModel(p sqlc.HTTPAccountRow, modelID string) bool {
	if modelID == "" {
		return false
	}
	if p.Models != "" {
		return slices.Contains(strings.Split(p.Models, ","), modelID)
	}
	return p.HostNetwork != 0
}

func pinChatAuthorization(ctx context.Context, q *sqlc.Queries, user, bot, runtime string, model engine.ModelRef, binding runnerGrant) (string, error) {
	grant, err := q.HTTPAccount(ctx, sqlc.HTTPAccountParams{UserID: user, RuntimeID: runtime, ProviderID: model.Provider})
	if errors.Is(err, sql.ErrNoRows) || err == nil && !httpAccountAllowsModel(grant, model.ModelID) {
		return "", ErrDenied
	}
	if err != nil {
		return "", err
	}
	if err := binding.check(ctx, q, user); err != nil {
		return "", err
	}
	auth := chatAuthorization{Primary: chatModelGrant{Model: model, Version: grant.GrantVersion + "/" + model.ModelID}, Runner: binding}
	fallback, err := q.ChatBackupModel(ctx, sqlc.ChatBackupModelParams{UserID: user, BotID: bot})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	backup := engine.ModelRef{Provider: fallback.FallbackProvider, ModelID: fallback.FallbackModelID}
	if backup != model && backup.ModelID != "" {
		version, err := q.HTTPAccount(ctx, sqlc.HTTPAccountParams{UserID: user, RuntimeID: runtime, ProviderID: backup.Provider})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if err == nil && httpAccountAllowsModel(version, backup.ModelID) {
			auth.Fallback = chatModelGrant{Model: backup, Version: version.GrantVersion + "/" + backup.ModelID}
		}
	}
	receipt, err := json.Marshal(auth)
	return string(receipt), err
}

// CheckModel checks whether the user's Bot can run the selected model.
func CheckModel(ctx context.Context, q *sqlc.Queries, user, bot string, model engine.ModelRef) error {
	runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: user, BotID: bot})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	_, err = pinChatAuthorization(ctx, q, user, bot, runtime, model, runnerGrant{})
	return err
}

func (c *Chat) configureProviders(ctx context.Context) error {
	return c.configureProvidersMode(ctx, false)
}

// StartupCatalog starts asynchronous startup model discovery for this account's saved providers.
func (c *Chat) StartupCatalog(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.configureProvidersMode(ctx, true)
}

// RefreshProviders synchronously applies saved providers and waits for discovery.
func (c *Chat) RefreshProviders(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.configureProvidersSync(ctx)
}

// ProviderDiscoveryFailure returns the last catalog discovery failure for providerID.
func (c *Chat) ProviderDiscoveryFailure(providerID string) string {
	return c.bots.Catalog.Failure(providerID)
}

// ModelReady reports whether providerID's catalog discovery has settled.
func (c *Chat) ModelReady(providerID string) error {
	return c.bots.Catalog.ModelReady(providerID)
}

// SyncModelsDev updates the account catalog's models.dev snapshot in the background.
func (c *Chat) SyncModelsDev(ctx context.Context) {
	c.bots.Catalog.SyncModelsDev(ctx)
}

// AvailableModels returns the configured model catalog for this account with capabilities and thinking levels.
func (c *Chat) AvailableModels(ctx context.Context) ([]engine.ModelInfo, error) {
	c.mu.Lock()
	providers, err := c.loadProviderSettings(ctx)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	discovery, err := c.bots.Catalog.ConfigureAsync(ctx, providers)
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if discovery != nil {
		_, _ = discovery.Wait(ctx)
	}
	return c.bots.Catalog.Available(ctx)
}

// ExtensionInfo returns the skill and MCP server names configured for one Bot workspace.
func (c *Chat) ExtensionInfo(ctx context.Context, botID string) (engine.ExtensionInfo, error) {
	runtime, err := c.q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: c.user, BotID: botID})
	if err != nil {
		return engine.ExtensionInfo{}, err
	}
	return c.bots.Extensions(ctx, runtime)
}

// RecoveryOutcome inspects the native recovery state of one pending input in this account's engine.
func (c *Chat) RecoveryOutcome(ctx context.Context, conv sqlc.Session, requestID string) (engine.Recovered, error) {
	if conv.UserID != c.user || !conv.ExecutionID.Valid {
		return engine.Recovered{}, ErrDenied
	}
	runtime, err := c.q.StoredTaskRuntime(ctx, sqlc.StoredTaskRuntimeParams{UserID: c.user, BotID: conv.BotID})
	if err != nil {
		return engine.Recovered{}, err
	}
	return c.bots.RecoveryOutcome(ctx, engine.Ref{BotID: runtime, ID: conv.ExecutionID.Int64}, requestID)
}

// Recover registers pending execution aborts and parent-input withdrawals on this account's engine.
func (c *Chat) Recover(ctx context.Context, refs []engine.Ref, withdrawals ...engine.RecoveryWithdrawal) error {
	return c.bots.Recover(ctx, refs, withdrawals...)
}

func (c *Chat) configureProvidersSync(ctx context.Context) error {
	providers, err := c.loadProviderSettings(ctx)
	if err != nil {
		return err
	}
	discovery, err := c.bots.Catalog.ConfigureAsync(ctx, providers)
	if err != nil {
		return err
	}
	_, err = discovery.Wait(ctx)
	return err
}

func (c *Chat) configureProvidersMode(ctx context.Context, startup bool) error {
	providers, err := c.loadProviderSettings(ctx)
	if err != nil {
		return err
	}
	if startup {
		_, err = c.bots.Catalog.ConfigureStartup(ctx, providers)
		return err
	}
	_, err = c.bots.Catalog.ConfigureAsync(ctx, providers)
	return err
}

func (c *Chat) loadProviderSettings(ctx context.Context) ([]engine.ProviderSettings, error) {
	resources, err := c.q.ChatProviders(ctx, c.user)
	if err != nil {
		return nil, err
	}
	providers := make([]engine.ProviderSettings, 0, len(resources))
	for _, p := range resources {
		if c.fakeModel && p.ID == "faux" && p.BaseUrl == engine.FauxProviderURL {
			continue
		}
		conn := settings.DecodeConnection(p.Connection)
		var models []string
		if p.Models != "" {
			models = strings.Split(p.Models, ",")
		}
		providers = append(providers, engine.ProviderSettings{
			ID: p.ID, Name: p.Name, API: p.Api, APIMode: conn.APIMode, BaseURL: p.BaseUrl, Models: models,
			ModelConfigs: settings.ParseModelConfigs(p.ModelConfigs),
			APIKey:       p.ApiKey, DirectoryID: p.DirectoryID, LegacyRoute: p.LegacyRoute,
			SessionToken: p.SessionToken, Connection: conn.ProviderConnection,
		})
	}
	if c.machines != nil {
		configured, err := c.q.ListAccountCLIProviders(ctx, c.user)
		if err != nil {
			return nil, err
		}
		for _, p := range configured {
			var models []string
			if p.Models != "" {
				models = strings.Split(p.Models, ",")
			}
			providers = append(providers, engine.ProviderSettings{ID: p.ID, Name: p.Name, API: "oar", Args: p.Args, RunnerID: p.RunnerID, Models: models})
		}
	}
	return providers, nil
}

func (c *Chat) Send(ctx context.Context, bot, requestID, text string, model engine.ModelRef, attachments ...engine.Attachment) (*engine.Submission, error) {
	// Serialize first conversation creation and catalog changes within one account.
	c.mu.Lock()
	defer c.mu.Unlock()
	scope := sqlc.ExecutionWorkspaceParams{UserID: c.user, BotID: bot}
	runtime, err := c.q.ExecutionWorkspace(ctx, scope)
	if err != nil {
		return nil, err
	}
	b, err := c.q.GetBot(ctx, bot)
	if err != nil {
		return nil, err
	}
	if b.OwnerID == c.user && model.ModelID == "" && model.Provider == "" {
		model = engine.ModelRef{Provider: b.ModelProvider, ModelID: b.ModelID}
	}
	saved, err := c.q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{UserID: c.user, BotID: bot, ChannelKey: session.MainKey})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	binding, err := sessionRunnerGrant(ctx, c.q, saved)
	if err != nil {
		return nil, err
	}
	receipt, err := pinChatAuthorization(ctx, c.q, c.user, bot, runtime, model, binding)
	if err != nil {
		return nil, err
	}
	if err = c.configureProviders(ctx); err != nil {
		return nil, err
	}
	opts := engine.Options{Model: model, Instructions: b.Instructions}
	s, err := c.q.EnsureSession(ctx, sqlc.EnsureSessionParams{UserID: c.user, BotID: bot, ChannelKey: "main", CreatedAt: time.Now().UnixMilli()})
	if err != nil {
		return nil, err
	}
	ref, err := c.conversation(ctx, runtime, s)
	if err != nil {
		return nil, err
	}
	return c.bots.Submit(ctx, ref, engine.Input{Options: opts, RequestID: requestID, Content: text, Attachments: attachments, Kind: "message", Origin: "web", Source: "dex:" + runtime + "/main", ChatGrant: receipt,
		BeforeAdmission: func(ctx context.Context) error {
			current, err := c.q.ExecutionWorkspace(ctx, scope)
			if err != nil {
				return err
			}
			if current != runtime {
				return ErrDenied
			}
			return authorizeChatModel(ctx, c.q, c.user, runtime, model, receipt)
		}})
}

type chatIntegrations struct {
	automations  *automation.ToolService
	vault        *vault.Store
	hostEnvs     *runner.Manager
	channels     *pairing.Service
	mcpTransport http.RoundTripper
	hostTools    func(string, engine.CLITools, func(context.Context, engine.TaskContext) error) *engine.Extension
	pluginTools  func(context.Context, engine.ExtensionRuntime) ([]*engine.Extension, error)
	botTools     *bot.Tools
}

// Chats holds exactly one engine per account for the lifetime of the server.
type Chats struct {
	quiesced       bool
	oar            dexoar.Config
	mu             sync.Mutex
	db             *sql.DB
	root           string
	active         map[string]*Chat
	transport      http.RoundTripper
	prefs          *settings.Service
	tasks          *tasktools.Service
	events         *session.Service
	changes        *change.Broker
	integrations   *chatIntegrations
	lifetime       context.Context
	machines       *runner.Runners
	cliMCP         *engine.CLIMCP
	runtime        engine.Config
	turnOffline    func(sessionID int64, waiting bool)
	runnerOnlineMu sync.Mutex
	runnerOnline   chan struct{}
}

func NewChats(lifetime context.Context, db *sql.DB, root string, transport http.RoundTripper, prefs *settings.Service) *Chats {
	if transport == nil {
		transport = providerHTTP
	}
	return &Chats{db: db, root: root, active: make(map[string]*Chat), transport: transport, prefs: prefs, lifetime: lifetime}
}

// SetTaskTools supplies Task tools before the first account engine opens.
func (c *Chats) SetTaskTools(tasks *tasktools.Service) { c.tasks = tasks }

func (c *Chats) SetEventTools(events *session.Service) { c.events = events }

// SetIntegrationVault supplies the control Vault before any account runtime opens.
func (c *Chats) SetIntegrationVault(store *vault.Store, transport http.RoundTripper) {
	c.integrations = &chatIntegrations{vault: store, mcpTransport: transport}
}

// SetAutomationTools supplies scoped Automation tools before account runtimes open.
func (c *Chats) SetAutomationTools(tools *automation.ToolService) { c.integrations.automations = tools }

// SetHostRunners supplies the host backend for owner-checked Automation runs.
func (c *Chats) SetHostRunners(envs *runner.Manager) { c.integrations.hostEnvs = envs }

// SetHostTools installs tools whose calls require a current administrator grant.
func (c *Chats) SetHostTools(build func(string, engine.CLITools, func(context.Context, engine.TaskContext) error) *engine.Extension) {
	c.integrations.hostTools = build
}

// SetPluginTools supplies granted plugin tool extensions for administrator bots.
func (c *Chats) SetPluginTools(build func(context.Context, engine.ExtensionRuntime) ([]*engine.Extension, error)) {
	c.integrations.pluginTools = build
}

// SetBotTools supplies administrator bot management tools before account runtimes open.
func (c *Chats) SetBotTools(tools *bot.Tools) { c.integrations.botTools = tools }

// MarkBotStale requests an idle reload of botID on active administrator runtimes.
func (c *Chats) MarkBotStale(botID, reason string) {
	c.mu.Lock()
	active := make([]*Chat, 0, len(c.active))
	for _, chat := range c.active {
		active = append(active, chat)
	}
	c.mu.Unlock()
	for _, chat := range active {
		if _, err := accountAdminEpoch(c.lifetime, chat.q, chat.user); err == nil {
			chat.bots.MarkStale(botID, reason)
		}
	}
}

// SetChannelTools supplies private channel tools before an account runtime opens.
func (c *Chats) SetChannelTools(channels *pairing.Service) { c.integrations.channels = channels }

// SetArtifactChanges supplies account Artifact notifications before the first engine opens.
func (c *Chats) SetArtifactChanges(changes *change.Broker) { c.changes = changes }

// SetCLI supplies the owner-checked outbound registry and turn bridge.
func (c *Chats) SetCLI(machines *runner.Runners, bridge *engine.CLIMCP) {
	c.machines, c.cliMCP = machines, bridge
}

// SetTurnOffline records when an admitted account CLI turn is waiting for a Runner.
func (c *Chats) SetTurnOffline(fn func(sessionID int64, waiting bool)) { c.turnOffline = fn }

// NotifyRunnerOnline wakes any admitted account CLI turns waiting for a Runner to reconnect.
func (c *Chats) NotifyRunnerOnline() {
	c.runnerOnlineMu.Lock()
	if c.runnerOnline != nil {
		close(c.runnerOnline)
		c.runnerOnline = nil
	}
	c.runnerOnlineMu.Unlock()
}

func (c *Chats) runnerOnlineCh() <-chan struct{} {
	c.runnerOnlineMu.Lock()
	defer c.runnerOnlineMu.Unlock()
	if c.runnerOnline == nil {
		c.runnerOnline = make(chan struct{})
	}
	return c.runnerOnline
}

// SetRuntimeConfig supplies the host process settings before the first account runtime opens.
func (c *Chats) SetRuntimeConfig(config engine.Config) { c.runtime = config }

// SetDexOARConfig applies the configured bundle to current and future account engines.
func (c *Chats) SetDexOARConfig(config dexoar.Config) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.oar = config
	for _, chat := range c.active {
		chat.bots.Catalog.SetDexOARConfig(config)
	}
}

func (c *Chats) For(user string) (*Chat, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active == nil {
		return nil, engine.ErrClosed
	}
	if chat := c.active[user]; chat != nil {
		return chat, nil
	}
	chat, err := openChatWithCLI(c.lifetime, c.db, c.root, user, c.transport, c.prefs, c.tasks, c.events, c.integrations, c.machines, c.cliMCP, c.changes, c.runtime)
	if err != nil {
		return nil, err
	}
	if c.quiesced {
		if err := chat.bots.Quiesce(c.lifetime); err != nil {
			return nil, errors.Join(err, chat.Close(c.lifetime))
		}
	}
	chat.bots.Catalog.SetDexOARConfig(c.oar)
	chat.artifacts.Changes = c.changes
	chat.turnOffline = c.turnOffline
	chat.runnerOnlineCh = c.runnerOnlineCh
	c.active[user] = chat
	return chat, nil
}

// MarkRunnerChanged requests an idle reload for open account Bots using runnerID.
func (c *Chats) MarkRunnerChanged(ctx context.Context, runnerID string) {
	c.mu.Lock()
	active := make([]*Chat, 0, len(c.active))
	for _, chat := range c.active {
		active = append(active, chat)
	}
	c.mu.Unlock()
	q := sqlc.New(c.db)
	bots, _ := q.ListActiveBotsByRunner(ctx, runnerID)
	for _, chat := range active {
		chat.bots.MarkRunnerChanged(runnerID)
		for _, bot := range bots {
			if runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: chat.user, BotID: bot.ID}); err == nil {
				chat.bots.MarkStale(runtime, "execution environment settings")
			}
		}
	}
}

// MarkRestorable marks open account Bots whose default Runner just came back online.
func (c *Chats) MarkRestorable(ctx context.Context, runnerID string) {
	c.mu.Lock()
	active := make([]*Chat, 0, len(c.active))
	for _, chat := range c.active {
		active = append(active, chat)
	}
	c.mu.Unlock()
	q := sqlc.New(c.db)
	bots, err := q.ListActiveBotsByRunner(ctx, runnerID)
	if err != nil {
		return
	}
	for _, chat := range active {
		for _, bot := range bots {
			if runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: chat.user, BotID: bot.ID}); err == nil {
				chat.bots.MarkStale(runtime, "machine connected")
			}
		}
	}
}

// CloseBot closes any open account Bot runtime for a deleted Bot so active streams end.
func (c *Chats) CloseBot(ctx context.Context, botID string) {
	c.mu.Lock()
	active := make([]*Chat, 0, len(c.active))
	for _, chat := range c.active {
		active = append(active, chat)
	}
	c.mu.Unlock()
	for _, chat := range active {
		if raw, ok := chat.botRuntimes.LoadAndDelete(botID); ok {
			if runtime, ok := raw.(string); ok && runtime != "" {
				_ = chat.bots.CloseBot(ctx, runtime)
			}
		}
	}
}

// Quiesce pauses admission to all account runtimes until Resume.
func (c *Chats) Quiesce(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var paused []*Chat
	for _, chat := range c.active {
		if err := chat.bots.Quiesce(ctx); err != nil {
			for _, prior := range paused {
				prior.bots.Resume()
			}
			return err
		}
		paused = append(paused, chat)
	}
	c.quiesced = true
	return nil
}

// Resume opens admission to all account runtimes.
func (c *Chats) Resume() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, chat := range c.active {
		chat.bots.Resume()
	}
	c.quiesced = false
}

func (c *Chats) Close(ctx context.Context) error {
	c.mu.Lock()
	active := c.active
	c.active = nil
	c.mu.Unlock()
	var errs []error
	for _, chat := range active {
		errs = append(errs, chat.Close(ctx))
	}
	return errors.Join(errs...)
}

// The caller holds mu and has checked access to this workspace.
func (c *Chat) conversation(ctx context.Context, runtime string, s sqlc.Session) (engine.Ref, error) {
	ref := engine.Ref{BotID: runtime, ID: s.ExecutionID.Int64}
	if !s.ExecutionID.Valid {
		current, err := c.q.GetSession(ctx, s.ID)
		if err != nil {
			return engine.Ref{}, err
		}
		if current.UserID != c.user || current.BotID != s.BotID {
			return engine.Ref{}, ErrDenied
		}
		if current.ExecutionID.Valid {
			return engine.Ref{BotID: runtime, ID: current.ExecutionID.Int64}, nil
		}
		ref, err = c.bots.Create(ctx, runtime, engine.Options{})
		if err != nil {
			return engine.Ref{}, err
		}
		if err = c.q.SetExecution(ctx, sqlc.SetExecutionParams{ID: s.ID, ExecutionID: sql.NullInt64{Int64: ref.ID, Valid: true}}); err != nil {
			return engine.Ref{}, err
		}
	}
	return ref, nil
}

func (c *Chat) Watch(ctx context.Context, bot string) (*engine.Watch, error) {
	return c.WatchSession(ctx, bot, 0)
}

func (c *Chat) WatchSession(ctx context.Context, bot string, sessionID int64) (*engine.Watch, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	runtime, err := c.q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: c.user, BotID: bot})
	if err != nil {
		return nil, err
	}
	c.botRuntimes.Store(bot, runtime)
	s, err := c.readSession(ctx, bot, sessionID)
	if err != nil {
		return nil, err
	}
	if !s.ExecutionID.Valid {
		if _, err = c.q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: c.user, BotID: bot}); errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		} else if err != nil {
			return nil, err
		}
	}
	ref, err := c.conversation(ctx, runtime, s)
	if err != nil {
		return nil, err
	}
	return c.bots.Watch(ctx, ref)
}

func (c *Chat) readSession(ctx context.Context, bot string, id int64) (sqlc.Session, error) {
	if id == 0 {
		return c.q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{UserID: c.user, BotID: bot, ChannelKey: "main"})
	}
	return c.q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{SessionID: id, UserID: c.user, BotID: bot})
}

func (c *Chat) Stop(ctx context.Context, bot, target string) error {
	return c.StopSession(ctx, bot, 0, target)
}

func (c *Chat) StopSession(ctx context.Context, bot string, sessionID int64, target string) error {
	runtime, err := c.q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: c.user, BotID: bot})
	if err != nil {
		return err
	}
	s, err := c.readSession(ctx, bot, sessionID)
	if err != nil {
		return err
	}
	if !s.ExecutionID.Valid {
		if s.ChannelKey == session.MainKey && target == "" {
			return engine.ErrInvalidInput
		}
		if target != "" {
			return engine.ErrStaleRunTarget
		}
		return nil
	}
	if s.ChannelKey == session.MainKey && target == "" {
		return engine.ErrInvalidInput
	}
	ref := engine.Ref{BotID: runtime, ID: s.ExecutionID.Int64}
	if target == "" {
		return c.bots.StopSession(ctx, ref)
	}
	return c.bots.StopTask(ctx, ref, target)
}

func (c *Chat) Uploads(ctx context.Context, bot string, write bool) (*upload.Store, error) {
	var runtime string
	var err error
	if write {
		runtime, err = c.q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: c.user, BotID: bot})
	} else {
		runtime, err = c.q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: c.user, BotID: bot})
	}
	if err != nil {
		return nil, err
	}
	return upload.New(filepath.Join(c.dir, "agents", runtime)), nil
}
