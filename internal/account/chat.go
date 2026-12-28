package account

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/channel/pairing"
	"github.com/vaayne/dex/internal/db/sqlc"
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
	mu            sync.Mutex
	integrationMu sync.Mutex
	user          string
	dir           string
	db            *sql.DB
	q             *sqlc.Queries
	bots          *engine.Bots
	artifacts     *artifact.Service
	machines      *runner.Runners
	cliMCP        *engine.CLIMCP
	cliChanges    *change.Broker
	cliRuntime    sync.Map // engine.Ref to the authorization of its active CLI handle
}

func OpenChat(conn *sql.DB, root, user string) (*Chat, error) {
	return openChat(conn, root, user, providerHTTP)
}

func openChat(conn *sql.DB, root, user string, transport http.RoundTripper) (*Chat, error) {
	return openChatWithCLI(context.Background(), conn, root, user, transport, nil, nil, nil, nil, nil, nil, nil)
}

func openChatWithCLI(ctx context.Context, conn *sql.DB, root, user string, transport http.RoundTripper, prefs *settings.Service, tasks *tasktools.Service, events *session.Service, integrations *chatIntegrations, machines *runner.Runners, cliMCP *engine.CLIMCP, changes *change.Broker) (*Chat, error) {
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
	c := &Chat{user: user, dir: dir, db: conn, q: q, machines: machines, cliMCP: cliMCP, cliChanges: changes}
	c.artifacts = artifact.New(dir, c.readArtifactUpload)
	c.artifacts.ChangeUser = user
	if err := c.artifacts.Start(); err != nil {
		return nil, errors.Join(err, c.artifacts.Close())
	}
	cfg := engine.Config{DataDir: dir, Home: filepath.Join(dir, "home"), BaseEnv: map[string]string{},
		ChatClient: func(ctx context.Context, runtime string, model engine.ModelRef, grant string) *http.Client {
			var auth chatAuthorization
			if err := json.Unmarshal([]byte(grant), &auth); err != nil {
				return nil
			}
			primary := providerTransport{q: q, user: user, runtimeID: runtime, model: auth.Primary.Model, grant: auth.Primary.Version, base: transport, runner: auth.Runner, taskAttention: auth.TaskAttention}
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
		ContextWindow: func(ctx context.Context, _ string) int {
			prefs, err := q.GetAccountPreferences(ctx, user)
			if err != nil {
				return 0
			}
			return int(prefs.ContextWindow.Int64)
		},
		AccountCLITools: func(runtime string, cli engine.CLITools) *engine.Extension {
			return prefs.AccountPromptTools(runtime, cli, func(ctx context.Context, q *sqlc.Queries, call engine.TaskContext) (string, error) {
				return accountToolUser(ctx, q, user, call)
			})
		},
		AccountTools: func(runtime string) []*engine.Extension {
			ext := []*engine.Extension{session.AccountArtifactExtension(runtime, c.artifactTools()), session.AccountCheckExtension(runtime, c.reportAutomation)}
			if tasks != nil {
				ext = append(ext, tasktools.AccountTaskExtension(runtime, tasks.WithArtifacts(c.artifacts).Handlers()))
			}
			if events != nil {
				ext = append(ext, events.AccountEventExtension(runtime), session.AccountPlanQuestionExtension(runtime, events.ToolAskUser))
			}
			if integrations != nil && integrations.channels != nil {
				ext = append(ext, pairing.ChannelExtensions(runtime, c.accountChannelTools(integrations.channels))...)
			}
			return ext
		},
		ChatFallback: func(grant string) engine.ModelRef {
			var auth chatAuthorization
			if err := json.Unmarshal([]byte(grant), &auth); err != nil {
				return engine.ModelRef{}
			}
			return auth.Fallback.Model
		},
	}
	if integrations != nil {
		cfg.AccountVaultMetadata = integrations.vault.ListWorkspace
		cfg.Vault = integrations.vault
		cfg.MCPServers = engine.NewAccountMCPStore(conn, user, integrations.mcpTransport)
	}
	if machines != nil {
		cfg.CLITurn = c.runCLITurn
	}
	bots, err := engine.New(cfg)
	if err != nil {
		return nil, errors.Join(err, c.artifacts.Close())
	}
	c.bots = bots
	if machines != nil {
		// Configure private models before a transcript read can reopen the Harness
		// and resume a native task. Configured account models do not use discovery.
		if err := c.configureProviders(ctx); err != nil {
			return nil, errors.Join(err, bots.Close(ctx), c.artifacts.Close())
		}
	}
	return c, nil
}

func (c *Chat) Close(ctx context.Context) error {
	if err := c.bots.Close(ctx); err != nil {
		return err
	}
	return c.artifacts.Close()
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
	Primary       chatModelGrant
	Fallback      chatModelGrant
	Runner        runnerGrant       `json:",omitzero"`
	CLI           *cliAuthorization `json:",omitempty"`
	TaskAttention string            `json:",omitempty"`
}

func accountToolUser(ctx context.Context, q *sqlc.Queries, user string, call engine.TaskContext) (string, error) {
	s, err := q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
		RuntimeID: call.BotID, ExecutionID: sql.NullInt64{Int64: call.ConversationID, Valid: true},
	})
	if err != nil {
		return "", err
	}
	if s.UserID != user || s.AbortPending != 0 || call.AccountOrigin != "web" || call.AccountSource != "dex:"+call.BotID+"/"+s.ChannelKey {
		return "", ErrDenied
	}
	personal, err := q.IsPersonalAccountSession(ctx, sqlc.IsPersonalAccountSessionParams{SessionID: s.ID, UserID: user})
	if err != nil {
		return "", err
	}
	if !personal {
		return "", ErrDenied
	}
	return user, authorizeChatModel(ctx, q, user, call.BotID, call.AccountModel, call.AccountGrant)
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

func pinChatAuthorization(ctx context.Context, q *sqlc.Queries, user, bot, runtime string, model engine.ModelRef, binding runnerGrant) (string, error) {
	grant, err := q.HTTPAccount(ctx, sqlc.HTTPAccountParams{UserID: user, RuntimeID: runtime, ProviderID: model.Provider})
	if errors.Is(err, sql.ErrNoRows) || err == nil && (model.ModelID == "" || !slices.Contains(strings.Split(grant.Models, ","), model.ModelID)) {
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
		if err == nil && slices.Contains(strings.Split(version.Models, ","), backup.ModelID) {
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
	resources, err := c.q.ChatProviders(ctx, c.user)
	if err != nil {
		return err
	}
	providers := make([]engine.ProviderSettings, 0, len(resources))
	for _, p := range resources {
		providers = append(providers, engine.ProviderSettings{ID: p.ID, Name: p.Name, API: p.Api, BaseURL: p.BaseUrl, Models: strings.Split(p.Models, ",")})
	}
	if c.machines != nil {
		configured, err := c.q.ListAccountCLIProviders(ctx, c.user)
		if err != nil {
			return err
		}
		for _, p := range configured {
			providers = append(providers, engine.ProviderSettings{ID: p.ID, Name: p.Name, API: "oar", Args: p.Args, RunnerID: p.RunnerID, Models: strings.Split(p.Models, ",")})
		}
	}
	_, err = c.bots.Catalog.ConfigureAsync(ctx, providers)
	return err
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
	opts := engine.Options{Model: model, Instructions: strings.TrimSpace(b.Instructions + "\n" + b.MainInstructions)}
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
	vault        *vault.Store
	channels     *pairing.Service
	mcpTransport http.RoundTripper
}

// Chats holds exactly one engine per account for the lifetime of the server.
type Chats struct {
	mu           sync.Mutex
	db           *sql.DB
	root         string
	active       map[string]*Chat
	transport    http.RoundTripper
	prefs        *settings.Service
	tasks        *tasktools.Service
	events       *session.Service
	changes      *change.Broker
	integrations *chatIntegrations
	lifetime     context.Context
	machines     *runner.Runners
	cliMCP       *engine.CLIMCP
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

// SetChannelTools supplies private channel tools before an account runtime opens.
func (c *Chats) SetChannelTools(channels *pairing.Service) { c.integrations.channels = channels }

// SetArtifactChanges supplies account Artifact notifications before the first engine opens.
func (c *Chats) SetArtifactChanges(changes *change.Broker) { c.changes = changes }

// SetCLI supplies the owner-checked outbound registry and turn bridge.
func (c *Chats) SetCLI(machines *runner.Runners, bridge *engine.CLIMCP) {
	c.machines, c.cliMCP = machines, bridge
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
	chat, err := openChatWithCLI(c.lifetime, c.db, c.root, user, c.transport, c.prefs, c.tasks, c.events, c.integrations, c.machines, c.cliMCP, c.changes)
	if err != nil {
		return nil, err
	}
	chat.artifacts.Changes = c.changes
	c.active[user] = chat
	return chat, nil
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
	var err error
	ref := engine.Ref{BotID: runtime, ID: s.ExecutionID.Int64}
	if !s.ExecutionID.Valid {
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
	s, err := c.readSession(ctx, bot, sessionID)
	if err != nil {
		return nil, err
	}
	if !s.ExecutionID.Valid {
		if s.ChannelKey != "main" {
			return nil, nil
		}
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
	runtime, err := c.q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: c.user, BotID: bot})
	if err != nil {
		return err
	}
	s, err := c.q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{UserID: c.user, BotID: bot, ChannelKey: "main"})
	if err != nil {
		return err
	}
	if !s.ExecutionID.Valid {
		return engine.ErrStaleRunTarget
	}
	return c.bots.StopTask(ctx, engine.Ref{BotID: runtime, ID: s.ExecutionID.Int64}, target)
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
