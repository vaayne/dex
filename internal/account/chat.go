package account

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/settings"
	"github.com/vaayne/dex/internal/upload"
)

// Chat owns a single user's catalog, memory root and open Harnesses.
type Chat struct {
	mu   sync.Mutex
	user string
	dir  string
	q    *sqlc.Queries
	bots *engine.Bots
}

func OpenChat(conn *sql.DB, root, user string) (*Chat, error) {
	return openChat(conn, root, user, providerHTTP, nil)
}

func openChat(conn *sql.DB, root, user string, transport http.RoundTripper, prefs *settings.Service) (*Chat, error) {
	if !filepath.IsLocal(user) || filepath.Base(user) != user || user == "." {
		return nil, ErrDenied
	}
	dir := root
	if user != "owner" {
		dir = filepath.Join(root, "users", user)
	}
	q := sqlc.New(conn)
	if prefs == nil {
		prefs = settings.New(conn, nil, nil, nil)
	}
	bots, err := engine.New(engine.Config{DataDir: dir, Home: filepath.Join(dir, "home"), BaseEnv: map[string]string{},
		ChatClient: func(ctx context.Context, runtime string, model engine.ModelRef, grant string) *http.Client {
			var auth chatAuthorization
			if err := json.Unmarshal([]byte(grant), &auth); err != nil {
				return nil
			}
			primary := providerTransport{q: q, user: user, runtimeID: runtime, model: auth.Primary.Model, grant: auth.Primary.Version, base: transport}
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
		AccountTools: func(runtime string) []*engine.Extension {
			return []*engine.Extension{prefs.AccountPromptTools(runtime, func(ctx context.Context, q *sqlc.Queries, call engine.TaskContext) (string, error) {
				return accountToolUser(ctx, q, user, call)
			})}
		},
		ChatFallback: func(grant string) engine.ModelRef {
			var auth chatAuthorization
			if err := json.Unmarshal([]byte(grant), &auth); err != nil {
				return engine.ModelRef{}
			}
			return auth.Fallback.Model
		},
	})
	if err != nil {
		return nil, err
	}
	return &Chat{user: user, dir: dir, q: q, bots: bots}, nil
}

func (c *Chat) Close(ctx context.Context) error { return c.bots.Close(ctx) }

func (c *Chat) History(ctx context.Context, bot string, before int64, limit int) (engine.History, error) {
	runtime, err := c.q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: c.user, BotID: bot})
	if err != nil {
		return engine.History{}, err
	}
	s, err := c.q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{UserID: c.user, BotID: bot, ChannelKey: "main"})
	if errors.Is(err, sql.ErrNoRows) || err == nil && !s.ExecutionID.Valid {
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
	Primary  chatModelGrant
	Fallback chatModelGrant
}

func accountToolUser(ctx context.Context, q *sqlc.Queries, user string, call engine.TaskContext) (string, error) {
	s, err := q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
		RuntimeID: call.BotID, ExecutionID: sql.NullInt64{Int64: call.ConversationID, Valid: true},
	})
	if err != nil {
		return "", err
	}
	if s.UserID != user || s.ChannelKey != "main" || s.AbortPending != 0 {
		return "", ErrDenied
	}
	var grant chatAuthorization
	if err := json.Unmarshal([]byte(call.AccountGrant), &grant); err != nil {
		return "", ErrDenied
	}
	primary := providerTransport{q: q, user: user, runtimeID: call.BotID, model: grant.Primary.Model, grant: grant.Primary.Version}
	source := primary
	switch call.AccountModel {
	case grant.Primary.Model:
	case grant.Fallback.Model:
		if grant.Fallback.Version == "" {
			return "", ErrDenied
		}
		source = providerTransport{q: q, user: user, runtimeID: call.BotID, model: grant.Fallback.Model, grant: grant.Fallback.Version, primary: &primary}
	default:
		return "", ErrDenied
	}
	if _, err := source.authorize(ctx); err != nil {
		return "", err
	}
	return user, nil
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
	resources, err := c.q.ChatProviders(ctx, c.user)
	if err != nil {
		return nil, err
	}
	var providers []engine.ProviderSettings
	allowed := false
	for _, p := range resources {
		models := strings.Split(p.Models, ",")
		if p.ID == model.Provider && slices.Contains(models, model.ModelID) {
			allowed = true
		}
		providers = append(providers, engine.ProviderSettings{ID: p.ID, Name: p.Name, API: p.Api, BaseURL: p.BaseUrl, Models: models})
	}
	if !allowed || model.ModelID == "" {
		return nil, ErrDenied
	}
	params := sqlc.HTTPAccountParams{UserID: c.user, RuntimeID: runtime, ProviderID: model.Provider}
	grant, err := c.q.HTTPAccount(ctx, params)
	if err != nil {
		return nil, err
	}
	auth := chatAuthorization{Primary: chatModelGrant{Model: model, Version: grant.GrantVersion + "/" + model.ModelID}}
	fallback, err := c.q.ChatBackupModel(ctx, sqlc.ChatBackupModelParams{UserID: c.user, BotID: b.ID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	backup := engine.ModelRef{Provider: fallback.FallbackProvider, ModelID: fallback.FallbackModelID}
	if backup != model && backup.ModelID != "" {
		version, err := c.q.HTTPAccount(ctx, sqlc.HTTPAccountParams{UserID: c.user, RuntimeID: runtime, ProviderID: backup.Provider})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil && slices.Contains(strings.Split(version.Models, ","), backup.ModelID) {
			auth.Fallback = chatModelGrant{Model: backup, Version: version.GrantVersion + "/" + backup.ModelID}
		}
	}
	receipt, err := json.Marshal(auth)
	if err != nil {
		return nil, err
	}
	if _, err = c.bots.Catalog.ConfigureAsync(ctx, providers); err != nil {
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
	return c.bots.Submit(ctx, ref, engine.Input{Options: opts, RequestID: requestID, Content: text, Attachments: attachments, Kind: "message", Origin: "web", Source: "dex:" + runtime + "/main", ChatGrant: string(receipt),
		BeforeAdmission: func(ctx context.Context) error {
			current, err := c.q.ExecutionWorkspace(ctx, scope)
			if err != nil {
				return err
			}
			if current != runtime {
				return ErrDenied
			}
			version, err := c.q.HTTPAccount(ctx, params)
			if err != nil {
				return err
			}
			if version.GrantVersion != grant.GrantVersion || !slices.Contains(strings.Split(version.Models, ","), model.ModelID) {
				return ErrDenied
			}
			return nil
		}})
}

// Chats holds exactly one engine per account for the lifetime of the server.
type Chats struct {
	mu        sync.Mutex
	db        *sql.DB
	root      string
	active    map[string]*Chat
	transport http.RoundTripper
	prefs     *settings.Service
}

func NewChats(db *sql.DB, root string, transport http.RoundTripper, prefs *settings.Service) *Chats {
	if transport == nil {
		transport = providerHTTP
	}
	return &Chats{db: db, root: root, active: make(map[string]*Chat), transport: transport, prefs: prefs}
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
	chat, err := openChat(c.db, c.root, user, c.transport, c.prefs)
	if err != nil {
		return nil, err
	}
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
	c.mu.Lock()
	defer c.mu.Unlock()
	runtime, err := c.q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: c.user, BotID: bot})
	if err != nil {
		return nil, err
	}
	s, err := c.q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{UserID: c.user, BotID: bot, ChannelKey: "main"})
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
