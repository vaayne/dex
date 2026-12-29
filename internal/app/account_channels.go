package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/channel"
	"github.com/vaayne/dex/internal/channel/delivery"
	"github.com/vaayne/dex/internal/channel/feishu"
	"github.com/vaayne/dex/internal/channel/pairing"
	"github.com/vaayne/dex/internal/channel/telegram"
	telegrampolicy "github.com/vaayne/dex/internal/channel/telegram/policy"
	"github.com/vaayne/dex/internal/channel/wechat"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/speech"
	"github.com/vaayne/dex/internal/upload"
	"github.com/vaayne/dex/internal/vault"
)

type accountChannelKey struct{ runtime, platform string }

type accountChannelRuntime struct {
	*delivery.Manager
	policy  *telegrampolicy.Policy
	binding sqlc.AccountChannelBindingRow
	hub     *accountChannelHub
	hook    *channel.Webhook
}

type accountChannelHub struct {
	ctx      context.Context
	db       *sql.DB
	q        *sqlc.Queries
	sessions *session.Service
	chats    *account.Chats
	changes  *change.Broker
	mu       sync.Mutex
	active   map[accountChannelKey]*accountChannelRuntime

	telegram *telegram.SetupService
	feishu   *feishu.SetupService
	wechat   *wechat.SetupService
	pairing  *pairing.Service
	wx       wechat.Options
}

type accountChannelGrant struct {
	Generation string
	Model      string
}

func newAccountChannelHub(ctx context.Context, conn *sql.DB, cfg Config, sessions *session.Service, chats *account.Chats, changes *change.Broker, secrets *vault.Store) *accountChannelHub {
	h := &accountChannelHub{
		ctx: ctx, db: conn, q: sqlc.New(conn), sessions: sessions, chats: chats, changes: changes,
		active: make(map[accountChannelKey]*accountChannelRuntime),
		wx:     wechat.Options{APIURL: cfg.WechatAPIURL, CDNURL: cfg.WechatCDNURL, HTTPClient: cfg.WechatHTTPClient, Version: cfg.Version},
	}
	mu := new(sync.Mutex)
	h.telegram = telegram.NewSetup(h.q, conn, mu, cfg.TelegramAPIURL, secrets, h.setTelegram, h.status("telegram"))
	h.feishu = feishu.NewSetup(h.q, conn, mu, cfg.FeishuAPIURL, cfg.FeishuAccountsURL, h.setFeishu, h.status("feishu"))
	h.wechat = wechat.NewSetup(h.q, conn, mu, h.wx, h.setWechat, h.status("wechat"))
	h.feishu.ConfigureAccountVault(secrets)
	h.wechat.ConfigureAccountVault(secrets)
	h.pairing = pairing.New(h.q, mu, h.telegram, h.feishu, h.wechat)
	h.pairing.ConfigureAccountWrites(conn)
	chats.SetChannelTools(h.pairing)

	sessions.ConfigureChannelReceipts(h.trackReaction, h.reactionAdmission)
	sessions.ConfigureAccountChannels(session.AccountChannelExecution{
		Check: h.check,
		Submit: func(ctx context.Context, conv sqlc.Session, input engine.Input, grant string) (*engine.Submission, error) {
			var stamp accountChannelGrant
			if err := json.Unmarshal([]byte(grant), &stamp); err != nil {
				return nil, account.ErrDenied
			}
			chat, err := chats.For(conv.UserID)
			if err != nil {
				return nil, err
			}
			if conv.ParentID.Valid {
				return chat.SubmitSession(ctx, conv, input)
			}
			return chat.SubmitBackground(ctx, conv, input, stamp.Model)
		},
		Denied: account.ErrDenied,
	})
	return h
}

func (h *accountChannelHub) trackReaction(runtime, origin, id string, source session.ChannelContext) {
	platform, _, ok := strings.Cut(origin, ":")
	if !ok {
		return
	}
	h.mu.Lock()
	r := h.active[accountChannelKey{runtime, platform}]
	h.mu.Unlock()
	if r != nil {
		r.TrackReaction(origin, id, source)
	}
}

func (h *accountChannelHub) reactionAdmission(runtime, origin, id string, sub *engine.Submission) {
	platform, _, ok := strings.Cut(origin, ":")
	if !ok {
		return
	}
	h.mu.Lock()
	r := h.active[accountChannelKey{runtime, platform}]
	h.mu.Unlock()
	if r != nil {
		r.ReactionAdmission(origin, id, sub)
	}
}

func (h *accountChannelHub) status(platform string) func(string) channel.Status {
	return func(runtime string) channel.Status {
		h.mu.Lock()
		r := h.active[accountChannelKey{runtime, platform}]
		h.mu.Unlock()
		if r == nil {
			return channel.Status{State: "off"}
		}
		return r.Status(platform)
	}
}

func (h *accountChannelHub) runningCount(runtime string) int64 {
	var n int64
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		if h.status(platform)(runtime).State == "running" {
			n++
		}
	}
	return n
}

func (h *accountChannelHub) replace(key accountChannelKey, build func(*accountChannelRuntime, *upload.Store) channel.Bot) {
	h.mu.Lock()
	old := h.active[key]
	delete(h.active, key)
	h.mu.Unlock()
	if old != nil {
		old.Close()
	}
	if build == nil || h.ctx.Err() != nil {
		return
	}
	binding, err := h.q.AccountChannelBinding(h.ctx, sqlc.AccountChannelBindingParams{RuntimeID: key.runtime, Platform: key.platform})
	if err != nil || verifyAccountChannelBinding(h.ctx, h.q, binding) != nil {
		return
	}
	chat, err := h.chats.For(binding.UserID)
	if err != nil {
		return
	}
	uploads, err := chat.Uploads(h.ctx, binding.BotID, true)
	if err != nil {
		return
	}
	policy := telegrampolicy.New(h.db, h.sessions, key.runtime)
	manager := delivery.New(h.ctx, h.db, h.sessions, key.runtime, pairing.RequirePairedChannel, map[string]delivery.Policy{"telegram": policy}, map[string]delivery.ReactionAuthorizer{
		"telegram": func(ctx context.Context, peer string, source session.ChannelContext) bool {
			return verifyAccountChannelBinding(ctx, h.q, binding) == nil && policy.ReactionAllowed(ctx, peer, source)
		},
		"feishu": func(ctx context.Context, peer string, source session.ChannelContext) bool {
			return verifyAccountChannelBinding(ctx, h.q, binding) == nil && feishu.ReactionAllowed(ctx, h.q, key.runtime, peer, source)
		},
	})
	r := &accountChannelRuntime{Manager: manager, policy: policy, binding: binding, hub: h}
	policy.ConfigureAccountAnswer(r.Receive)
	manager.ScopeDelivery(delivery.AccountDelivery{
		User: binding.UserID, Bot: binding.BotID, Denied: account.ErrDenied,
		CheckReply: r.canSend,
		PinWebhook: func(ctx context.Context, q *sqlc.Queries, _ string) (string, error) {
			return r.pin(ctx, q)
		},
	})
	bot := build(r, uploads)
	if receiver, ok := bot.(channel.WebhookReceiver); ok {
		r.hook = receiver.InboundWebhook()
	}
	manager.Set(key.platform, bot)
	h.mu.Lock()
	if h.ctx.Err() != nil {
		h.mu.Unlock()
		r.Close()
		return
	}
	h.active[key] = r
	h.mu.Unlock()
	h.changes.PublishFor(binding.UserID, change.TopicBots)
}

func (h *accountChannelHub) setTelegram(runtime string, cfg *telegram.Config) {
	key := accountChannelKey{runtime, "telegram"}
	if cfg == nil {
		h.replace(key, nil)
		return
	}
	h.replace(key, func(r *accountChannelRuntime, files *upload.Store) channel.Bot {
		safe := *cfg
		safe.DirectMedia, safe.Uploads = false, files
		safe.Speech = r.speechEndpoint
		pair := safe.Pair
		safe.Pair = func(ctx context.Context, code string, user int64) ([]int64, error) {
			active, err := r.setupContext(ctx)
			if errors.Is(err, account.ErrDenied) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			return pair(active, code, user)
		}
		return telegram.New(safe, r)
	})
}

func (h *accountChannelHub) setFeishu(runtime string, cfg *feishu.Config) {
	key := accountChannelKey{runtime, "feishu"}
	if cfg == nil {
		h.replace(key, nil)
		return
	}
	h.replace(key, func(r *accountChannelRuntime, files *upload.Store) channel.Bot {
		return feishu.New(*cfg, r, files, func(ctx context.Context, owner, code string) (bool, error) {
			active, err := r.setupContext(ctx)
			if errors.Is(err, account.ErrDenied) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			return h.feishu.Pair(active, runtime, owner, code)
		})
	})
}

func (h *accountChannelHub) setWechat(runtime string, cfg *wechat.Config) {
	key := accountChannelKey{runtime, "wechat"}
	if cfg == nil {
		h.replace(key, nil)
		return
	}
	h.replace(key, func(r *accountChannelRuntime, files *upload.Store) channel.Bot {
		return wechat.New(*cfg, h.wx, h.q, r, files)
	})
}

func (h *accountChannelHub) restore() error {
	bindings, err := h.q.ListAccountChannelBindings(h.ctx)
	if err != nil {
		return err
	}
	for _, entry := range bindings {
		binding, err := h.q.AccountChannelBinding(h.ctx, sqlc.AccountChannelBindingParams(entry))
		if err != nil {
			return err
		}
		if err := verifyAccountChannelBinding(h.ctx, h.q, binding); errors.Is(err, account.ErrDenied) {
			continue
		} else if err != nil {
			return err
		}
		scope := binding.RuntimeID
		switch binding.Platform {
		case "telegram":
			cfg, err := h.telegram.Config(h.ctx, scope)
			if err != nil {
				return err
			}
			h.setTelegram(scope, cfg)
		case "feishu":
			cfg, err := h.feishu.Config(h.ctx, scope)
			if err != nil {
				return err
			}
			h.setFeishu(scope, cfg)
		case "wechat":
			cfg, err := h.wechat.Config(h.ctx, scope)
			if err != nil {
				return err
			}
			h.setWechat(scope, cfg)
		}
	}
	return nil
}

func (h *accountChannelHub) close() {
	h.mu.Lock()
	active := h.active
	h.active = make(map[accountChannelKey]*accountChannelRuntime)
	h.mu.Unlock()
	for _, r := range active {
		r.Close()
	}
}

func (h *accountChannelHub) stopBot(botID string) {
	h.mu.Lock()
	var stopped []*accountChannelRuntime
	for key, r := range h.active {
		if key.runtime == botID || r.binding.BotID == botID {
			delete(h.active, key)
			stopped = append(stopped, r)
		}
	}
	h.mu.Unlock()
	for _, r := range stopped {
		r.Close()
	}
}

func verifyAccountChannelBinding(ctx context.Context, q *sqlc.Queries, binding sqlc.AccountChannelBindingRow) error {
	grant, err := q.AccountBotAccess(ctx, sqlc.AccountBotAccessParams{UserID: binding.UserID, RuntimeID: binding.RuntimeID})
	if errors.Is(err, sql.ErrNoRows) || err == nil && grant != binding.BotGrant {
		return account.ErrDenied
	}
	return err
}

func (r *accountChannelRuntime) setupContext(ctx context.Context) (context.Context, error) {
	if err := verifyAccountChannelBinding(ctx, r.hub.q, r.binding); err != nil {
		return ctx, err
	}
	scoped, err := db.WithChannelWorkspace(ctx, r.hub.q, r.binding.UserID, r.binding.RuntimeID)
	if db.ChannelWorkspaceGrant(scoped) != r.binding.BotGrant {
		return ctx, account.ErrDenied
	}
	return scoped, err
}

func (r *accountChannelRuntime) pin(ctx context.Context, q *sqlc.Queries) (string, error) {
	if err := verifyAccountChannelBinding(ctx, q, r.binding); err != nil {
		return "", err
	}
	target := sqlc.Session{UserID: r.binding.UserID, BotID: r.binding.BotID}
	if main, err := q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{UserID: r.binding.UserID, BotID: r.binding.BotID, ChannelKey: session.MainKey}); err == nil {
		target = main
	}
	grant, err := account.PinTaskDelivery(ctx, q, target)
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(accountChannelGrant{Generation: r.binding.Generation, Model: grant})
	return string(encoded), err
}

func (h *accountChannelHub) check(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, runtime, peer string, identity session.ChannelContext, pinned string) error {
	platform, _, _ := strings.Cut(peer, ":")
	current, err := q.AccountChannelBinding(ctx, sqlc.AccountChannelBindingParams{RuntimeID: runtime, Platform: platform})
	if errors.Is(err, sql.ErrNoRows) {
		return account.ErrDenied
	}
	if err != nil {
		return err
	}
	var stamp accountChannelGrant
	if current.UserID != conv.UserID || json.Unmarshal([]byte(pinned), &stamp) != nil || stamp.Generation != current.Generation {
		return account.ErrDenied
	}
	if current.BotID != conv.BotID {
		if !conv.ParentID.Valid {
			return account.ErrDenied
		}
		if _, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: conv.UserID, BotID: conv.BotID}); errors.Is(err, sql.ErrNoRows) {
			return account.ErrDenied
		} else if err != nil {
			return err
		}
	}
	if err := verifyAccountChannelBinding(ctx, q, current); err != nil {
		return err
	}
	if err := requireAccountChannelPeer(ctx, q, runtime, peer, identity); errors.Is(err, pairing.ErrNotPaired) {
		return account.ErrDenied
	} else if err != nil {
		return err
	}
	return account.CheckEventGrant(ctx, q, current.UserID, current.BotID, stamp.Model)
}

// webhook routes each verified callback to one account's active platform binding.
func (h *accountChannelHub) webhook(w http.ResponseWriter, req *http.Request) {
	platform, id := req.PathValue("platform"), req.PathValue("botId")
	payload, err := io.ReadAll(req.Body)
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		} else {
			w.WriteHeader(http.StatusBadRequest)
		}
		return
	}
	h.mu.Lock()
	var candidates []*accountChannelRuntime
	for key, r := range h.active {
		if key.platform == platform && (key.runtime == id || r.binding.BotID == id) && r.hook != nil {
			candidates = append(candidates, r)
		}
	}
	h.mu.Unlock()
	var chosen *accountChannelRuntime
	rejected, status := 0, http.StatusNotFound
	for _, r := range candidates {
		if err := verifyAccountChannelBinding(req.Context(), h.q, r.binding); err != nil {
			continue
		}
		if _, decoded := r.hook.Decode(req.Header, payload); decoded == http.StatusOK {
			if chosen != nil {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			chosen = r
		} else {
			rejected++
			status = decoded
		}
	}
	if chosen == nil {
		if rejected != 1 {
			status = http.StatusNotFound
		}
		w.WriteHeader(status)
		return
	}
	req.Body = io.NopCloser(bytes.NewReader(payload))
	chosen.Webhook(w, req, platform)
}

func (r *accountChannelRuntime) Receive(ctx context.Context, peer, source string, message session.Message) error {
	if channel.IsFeedbackCommand(message.Content) {
		reply, err := r.RenderFeedback(r.binding.Platform, message.Content)
		if err != nil {
			return err
		}
		return r.queueChannelNotice(ctx, peer, source, message.ChannelContext, "", reply)
	}
	cmd := strings.TrimSpace(message.Content)
	isCommand := cmd == "/clear" || cmd == "/new" || cmd == "/stop" || cmd == "/help" || r.policy.IsCommand(cmd)
	if isCommand && message.AlbumSource == "" && len(message.Attachments) == 0 {
		if err := verifyAccountChannelBinding(ctx, r.hub.q, r.binding); err != nil {
			if errors.Is(err, account.ErrDenied) {
				return nil
			}
			return err
		}
		if err := requireAccountChannelPeer(ctx, r.hub.q, r.binding.RuntimeID, peer, message.ChannelContext); errors.Is(err, pairing.ErrNotPaired) {
			return nil
		} else if err != nil {
			return err
		}
		return r.Manager.Receive(ctx, peer, source, message)
	}
	grant := session.ChannelExecutionGrant(ctx)
	var err error
	if grant == "" {
		grant, err = r.pin(ctx, r.hub.q)
	}
	if err == nil {
		err = r.hub.sessions.AcceptAccountChannelMessage(ctx, r.binding.UserID, r.binding.BotID, r.binding.RuntimeID, peer, source, grant, message)
	}
	if errors.Is(err, account.ErrDenied) || errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func (r *accountChannelRuntime) Report(name string, status channel.Status) {
	r.Manager.Report(name, status)
	r.hub.changes.PublishFor(r.binding.UserID, change.TopicBots)
}

func (r *accountChannelRuntime) Source(ctx context.Context, source string) (session.SourceReceipt, error) {
	id, err := session.SubmissionSourceIn(ctx, r.hub.q, r.binding.UserID, source)
	if err != nil {
		return session.SourceReceipt{}, err
	}
	if id == "" {
		staged, err := telegrampolicy.LookupStagedSourceIn(ctx, r.hub.q, r.binding.UserID, source, true)
		if err != nil {
			return session.SourceReceipt{}, err
		}
		if staged.BotID != "" && staged.BotID != r.binding.BotID {
			return session.SourceReceipt{}, session.ErrNotFound
		}
		if staged.SubmissionID == "" {
			return session.SourceReceipt{Staged: staged.OwnsUploads}, nil
		}
		id = staged.SubmissionID
	}
	sub, err := r.hub.q.GetSubmission(ctx, id)
	if err != nil {
		return session.SourceReceipt{}, err
	}
	conv, err := r.hub.q.GetSession(ctx, sub.SessionID)
	if err != nil || conv.UserID != r.binding.UserID || conv.BotID != r.binding.BotID {
		return session.SourceReceipt{}, err
	}
	return session.SourceReceipt{ID: id, SessionID: sub.SessionID, Pending: sub.Status == "pending" && sub.ChannelRevoked == 0}, nil
}

func (r *accountChannelRuntime) ReceivedSource(ctx context.Context, source string) (bool, error) {
	id, err := session.SubmissionSourceIn(ctx, r.hub.q, r.binding.UserID, source)
	if err != nil || id != "" {
		return id != "", err
	}
	staged, err := telegrampolicy.LookupStagedSourceIn(ctx, r.hub.q, r.binding.UserID, source, false)
	return staged.Received, err
}

func (r *accountChannelRuntime) IsCommand(text string) bool {
	return r.policy.IsCommand(text)
}
func (r *accountChannelRuntime) QueueChannelNotice(ctx context.Context, peer, source string, identity session.ChannelContext, body string) error {
	return r.queueChannelNotice(ctx, peer, source, identity, body, "")
}

func (r *accountChannelRuntime) queueChannelNotice(ctx context.Context, peer, source string, identity session.ChannelContext, body, feedback string) error {
	tx, err := r.hub.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := r.hub.q.WithTx(tx)
	if err := q.LockTaskWriter(ctx); err != nil {
		return err
	}
	allowed, err := r.canSendNotice(ctx, q, peer, identity)
	if err != nil || !allowed {
		return err
	}
	now := time.Now().UnixMilli()
	target, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{
		BotID: r.binding.BotID, UserID: r.binding.UserID, ChannelKey: session.MainKey, CreatedAt: now,
	})
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(identity)
	if err != nil {
		return err
	}
	id := "account-notice:" + r.binding.Generation + ":" + source
	kind := "control"
	if feedback != "" {
		kind = "feedback"
		if err := q.CreateFeedbackCommand(ctx, sqlc.CreateFeedbackCommandParams{
			BotID: r.binding.BotID, SourceKey: id, Peer: peer, ChannelContext: string(encoded),
			ReceivedAt: session.ChannelReceiptAt(ctx),
		}); err != nil {
			return err
		}
	}
	if _, err := q.InsertOutboxMessage(ctx, sqlc.InsertOutboxMessageParams{
		ID: id, EventID: id, BotID: r.binding.BotID, SessionID: target.ID,
		Kind: kind, Peer: peer, ChannelContext: string(encoded), Body: body, TopicKey: r.binding.Generation,
		RenderedMessage: feedback,
		Status:          "pending", CreatedAt: now,
	}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.Notify(peer)
	return nil
}

func (h *accountChannelHub) notifyPeer(peer string) {
	platform, _, ok := strings.Cut(peer, ":")
	if !ok {
		return
	}
	h.mu.Lock()
	var targets []*accountChannelRuntime
	for key, r := range h.active {
		if key.platform == platform {
			targets = append(targets, r)
		}
	}
	h.mu.Unlock()
	for _, r := range targets {
		r.Notify(peer)
	}
}

func (h *accountChannelHub) notifyAutomation(bot, peer string) {
	platform, _, _ := strings.Cut(peer, ":")
	h.mu.Lock()
	active := h.active[accountChannelKey{bot, platform}]
	h.mu.Unlock()
	if active != nil {
		active.Notify(peer)
	}
}

func (r *accountChannelRuntime) canSendAutomation(ctx context.Context, runtime, id string) (bool, error) {
	q := r.hub.q
	row, err := q.GetOutboxMessage(ctx, id)
	if err != nil || row.Status != "pending" {
		return false, err
	}
	conv, err := q.GetSession(ctx, row.SessionID)
	if err != nil {
		return false, err
	}
	if runtime != r.binding.RuntimeID || row.BotID != r.binding.BotID ||
		conv.BotID != r.binding.BotID || conv.UserID != r.binding.UserID {
		return false, nil
	}
	var route struct {
		session.ChannelContext `json:",inline"`
		Generation             string `json:"automationGeneration"`
	}
	if err := json.Unmarshal([]byte(row.ChannelContext), &route); err != nil {
		return false, err
	}
	if route.Generation != r.binding.Generation {
		return false, nil
	}
	runID, ok := strings.CutPrefix(strings.TrimPrefix(row.EventID, "file:"), "remind:")
	if !ok || runID == "" || row.SourceSubmissionID.Valid && row.SourceSubmissionID.String != runID {
		return false, nil
	}
	allowed, err := account.CanNotifyAutomation(ctx, q, conv, runID)
	if err != nil || !allowed {
		return false, err
	}
	// An Automation target names the paired Telegram user directly.
	if sender, ok := strings.CutPrefix(row.Peer, "telegram:"); ok {
		route.SenderID = sender
	}
	return r.canSendNotice(ctx, q, row.Peer, route.ChannelContext)
}

func (r *accountChannelRuntime) canSend(ctx context.Context, runtime, id string) (bool, error) {
	if strings.HasPrefix(id, "automation:") || strings.HasPrefix(id, "file:automation:") {
		return r.canSendAutomation(ctx, runtime, id)
	}
	row, err := r.hub.q.GetOutboxMessage(ctx, id)
	if err != nil {
		return false, err
	}
	if !strings.HasPrefix(id, "account-notice:") && row.SourceSubmissionID.Valid {
		ok, err := r.hub.sessions.CanSendAccountChannelReply(ctx, runtime, id)
		if err != nil || ok {
			return ok, err
		}
		if (row.Kind != "proactive" && row.Kind != "file") || row.Status != "pending" || runtime != r.binding.RuntimeID || row.BotID != r.binding.BotID {
			return false, nil
		}
		conv, err := r.hub.q.GetSession(ctx, row.SessionID)
		if err != nil || conv.BotID != r.binding.BotID || conv.UserID != r.binding.UserID {
			return false, err
		}
		var identity session.ChannelContext
		if err := json.Unmarshal([]byte(row.ChannelContext), &identity); err != nil {
			return false, fmt.Errorf("decode channel notice context: %w", err)
		}
		if sender, ok := strings.CutPrefix(row.Peer, "telegram:"); ok && identity.SenderID == "" {
			identity.SenderID = sender
		}
		return r.canSendNotice(ctx, r.hub.q, row.Peer, identity)
	}
	if row.Status != "pending" || row.SourceSubmissionID.Valid || runtime != r.binding.RuntimeID {
		return false, nil
	}
	if strings.HasPrefix(id, "account-notice:") {
		conv, err := r.hub.q.GetSession(ctx, row.SessionID)
		if err != nil {
			return false, err
		}
		if (row.Kind != "control" && row.Kind != "feedback") || row.BotID != r.binding.BotID ||
			conv.BotID != r.binding.BotID || conv.UserID != r.binding.UserID || row.TopicKey != r.binding.Generation {
			return false, nil
		}
	} else if row.Kind != "command" && row.Kind != "control" && row.Kind != "feedback" {
		return false, nil
	}
	var identity session.ChannelContext
	if err := json.Unmarshal([]byte(row.ChannelContext), &identity); err != nil {
		return false, fmt.Errorf("decode channel notice context: %w", err)
	}
	return r.canSendNotice(ctx, r.hub.q, row.Peer, identity)
}

func (r *accountChannelRuntime) canSendNotice(ctx context.Context, q *sqlc.Queries, peer string, identity session.ChannelContext) (bool, error) {
	binding, err := q.AccountChannelBinding(ctx, sqlc.AccountChannelBindingParams{
		RuntimeID: r.binding.RuntimeID, Platform: r.binding.Platform,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if binding.Generation != r.binding.Generation {
		return false, nil
	}
	if err := verifyAccountChannelBinding(ctx, q, r.binding); err != nil {
		if errors.Is(err, account.ErrDenied) {
			return false, nil
		}
		return false, err
	}
	err = requireAccountChannelPeer(ctx, q, r.binding.RuntimeID, peer, identity)
	if errors.Is(err, pairing.ErrNotPaired) {
		return false, nil
	}
	return err == nil, err
}

// Telegram authorizes the sender. Its destination chat ID is used for delivery.
func requireAccountChannelPeer(ctx context.Context, q *sqlc.Queries, runtime, peer string, identity session.ChannelContext) error {
	if strings.HasPrefix(peer, "telegram:") {
		if identity.SenderID == "" {
			return pairing.ErrNotPaired
		}
		peer = "telegram:" + identity.SenderID
	}
	return pairing.RequirePairedChannel(ctx, q, runtime, peer, identity.AccountID)
}

func (r *accountChannelRuntime) TelegramInputAllowed(ctx context.Context, peer string, identity session.ChannelContext) (bool, error) {
	if err := verifyAccountChannelBinding(ctx, r.hub.q, r.binding); err != nil {
		if errors.Is(err, account.ErrDenied) {
			return false, nil
		}
		return false, err
	}
	err := requireAccountChannelPeer(ctx, r.hub.q, r.binding.RuntimeID, peer, identity)
	if errors.Is(err, pairing.ErrNotPaired) {
		return false, nil
	}
	return err == nil, err
}
func (r *accountChannelRuntime) SetTelegramRetryAt(ctx context.Context, token string, until int64) error {
	return r.hub.q.SetTelegramRetryAt(ctx, sqlc.SetTelegramRetryAtParams{BotID: r.binding.RuntimeID, Token: token, RetryAt: until})
}
func (r *accountChannelRuntime) ClaimTelegramCallback(ctx context.Context, id, peer, remote string, identity session.ChannelContext) (bool, error) {
	if err := verifyAccountChannelBinding(ctx, r.hub.q, r.binding); err != nil {
		if errors.Is(err, account.ErrDenied) {
			return false, nil
		}
		return false, err
	}
	return r.policy.ClaimTelegramCallback(ctx, id, peer, remote, identity, r.CompleteCommand)
}

func (r *accountChannelRuntime) speechEndpoint(ctx context.Context, id string) (speech.Endpoint, error) {
	if err := verifyAccountChannelBinding(ctx, r.hub.q, r.binding); err != nil {
		return speech.Endpoint{}, err
	}
	row, err := r.hub.q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{ID: id, UserID: r.binding.UserID})
	if err != nil {
		return speech.Endpoint{}, errors.New("speech provider is not configured")
	}
	if row.BaseUrl == "" || row.LegacyRoute != "" || row.DirectoryID == "cloudflare-ai-gateway" || (row.Api != "openai-completions" && row.Api != "openai-responses") {
		return speech.Endpoint{}, errors.New("speech needs an explicit OpenAI-compatible provider base URL")
	}
	key := row.ApiKey
	if strings.HasPrefix(key, "op://") {
		chat, err := r.hub.chats.For(r.binding.UserID)
		if err != nil {
			return speech.Endpoint{}, errors.New("speech provider credentials are unavailable")
		}
		key, err = chat.ResolveProviderAPIKey(ctx, key)
		if err != nil {
			return speech.Endpoint{}, errors.New("speech provider credentials are unavailable")
		}
	}
	return speech.Endpoint{URL: row.BaseUrl, APIKey: key}, nil
}

func (r *accountChannelRuntime) SpeechInput(ctx context.Context, source string) (*session.Message, bool, error) {
	return r.policy.SpeechInput(ctx, source)
}
func (r *accountChannelRuntime) FinishSpeechInput(ctx context.Context, source string, album bool) error {
	return r.policy.FinishSpeechInput(ctx, source, album)
}
func (r *accountChannelRuntime) StoreTelegramAlbum(ctx context.Context, peer, source string, msg session.Message) error {
	return r.policy.StoreTelegramAlbum(ctx, peer, source, msg)
}
func (r *accountChannelRuntime) ReadyTelegramAlbums(ctx context.Context) ([]telegram.Album, time.Duration, error) {
	return r.policy.ReadyTelegramAlbums(ctx)
}
func (r *accountChannelRuntime) FinishTelegramAlbum(ctx context.Context, source string) error {
	return r.policy.FinishTelegramAlbum(ctx, source)
}
func (r *accountChannelRuntime) CleanupTelegramAlbums(ctx context.Context, store *upload.Store) error {
	return r.policy.CleanupTelegramAlbums(ctx, store)
}

func (r *accountChannelRuntime) Transcribe(ctx context.Context, peer, source string, msg session.Message, duration int, options speech.Options, resolve speech.Resolve, store *upload.Store) (session.Message, error) {
	return r.policy.Transcribe(ctx, peer, source, msg, duration, options, resolve, store)
}
