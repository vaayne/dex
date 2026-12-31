package app

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/channel"
	"github.com/vaayne/dex/internal/channel/delivery"
	"github.com/vaayne/dex/internal/channel/feishu"
	"github.com/vaayne/dex/internal/channel/pairing"
	"github.com/vaayne/dex/internal/channel/telegram"
	telegrampolicy "github.com/vaayne/dex/internal/channel/telegram/policy"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

func bindSessionChannels(sessions *session.Service) {
	sessions.ConfigureChannelPolicy(session.ChannelPolicy{
		CheckPeer: func(peer string) error {
			if strings.HasPrefix(peer, "telegram:") {
				return telegrampolicy.CheckPeer(peer)
			}
			if !channelRoute(peer).User {
				return session.ErrChannelUnauthorized
			}
			return nil
		},
		CheckInputIn: func(ctx context.Context, q *sqlc.Queries, botID, peer string, source session.ChannelContext) error {
			var err error
			if strings.HasPrefix(peer, "telegram:") {
				err = telegrampolicy.CheckInputActorIn(ctx, q, botID, peer, source)
			} else {
				err = pairing.RequirePairedChannel(ctx, q, botID, peer, source.AccountID)
			}
			// Keep the platform error and mark a lost binding, unlike a storage failure.
			if errors.Is(err, telegrampolicy.ErrTelegramUnauthorized) || errors.Is(err, pairing.ErrNotPaired) {
				return errors.Join(session.ErrChannelUnauthorized, err)
			}
			return err
		},
		CheckCommandIn:  checkChannelCommandIn,
		Route:           channelRoute,
		ShapeAttachment: shapeChannelAttachment,
	})
	sessions.ConfigureChannelStaging(telegrampolicy.LookupStagedSourceIn, telegrampolicy.CheckInputIn, telegrampolicy.DiscardStagedIn)
}

func checkChannelCommandIn(ctx context.Context, q *sqlc.Queries, source, botID string, sessionID int64) error {
	if source == "" {
		return nil
	}
	command, err := q.GetChannelCommand(ctx, source)
	if errors.Is(err, sql.ErrNoRows) {
		return telegrampolicy.CheckCommandIn(ctx, q, source, botID, sessionID)
	}
	if err != nil {
		return err
	}
	if err := telegrampolicy.CheckCommandIn(ctx, q, source, command.BotID, sessionID); err != nil {
		return err
	}
	// Revocation ends delivery even if the user pairs again before the effect acquires the writer.
	var actor session.ChannelContext
	if err := json.Unmarshal([]byte(command.ChannelContext), &actor); err != nil {
		return err
	}
	target, err := actor.Binding(ctx, q, command.BotID, command.Peer)
	if err != nil {
		return err
	}
	if command.DeliveredAt.Valid || (command.BotID != botID && target.TargetBot != botID) || (!strings.HasPrefix(command.Command, "/answer ") && target.TargetSessionID != sessionID) {
		return session.ErrChannelUnauthorized
	}
	return nil
}

func channelRoute(peer string) session.ChannelRoute {
	platform, _, ok := strings.Cut(peer, ":")
	if !ok {
		return session.ChannelRoute{}
	}
	switch platform {
	case "telegram":
		return session.ChannelRoute{User: telegrampolicy.PrivatePeer(peer), Quote: true}
	case "feishu":
		return session.ChannelRoute{User: true, Quote: true}
	case "wechat":
		return session.ChannelRoute{User: true}
	default:
		return session.ChannelRoute{}
	}
}

func shapeChannelAttachment(peer, text, url string, size int) (string, bool) {
	platform, _, ok := strings.Cut(peer, ":")
	if ok && platform == "telegram" {
		return telegram.NotificationWithArtifact(text, url, size)
	}
	return channel.ArtifactReference(text, url), false
}

// botChannels wires the Telegram adapter's inbound interface to the manager
// and the Telegram policy. Feishu and WeChat only use the manager.
type botChannels struct {
	*delivery.Manager
	*telegrampolicy.Policy
}

func newBotChannels(ctx context.Context, db *sql.DB, sessions *session.Service, botID string) *botChannels {
	policy := telegrampolicy.New(db, sessions, botID)
	q := sqlc.New(db)
	manager := delivery.New(ctx, db, sessions, botID, pairing.RequirePairedChannel, map[string]delivery.Policy{"telegram": policy}, map[string]delivery.ReactionAuthorizer{
		"telegram": policy.ReactionAllowed,
		"feishu": func(ctx context.Context, peer string, source session.ChannelContext) bool {
			return feishu.ReactionAllowed(ctx, q, botID, peer, source)
		},
	})
	return &botChannels{Manager: manager, Policy: policy}
}

func (b *botChannels) ClaimTelegramCallback(ctx context.Context, id, peer, remote string, identity session.ChannelContext) (bool, error) {
	return b.Policy.ClaimTelegramCallback(ctx, id, peer, remote, identity, b.CompleteCommand)
}

type channelKey struct{ platform, address string }

type channelRegistry struct {
	mu       sync.Mutex
	ctx      context.Context
	db       *sql.DB
	sessions *session.Service
	changes  *change.Broker
	managers map[channelKey]*botChannels
}

func (r *channelRegistry) channel(platform, address string) *botChannels {
	id := channelKey{platform, address}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.managers[id] == nil {
		manager := newBotChannels(r.ctx, r.db, r.sessions, address)
		manager.Changes = r.changes
		r.managers[id] = manager
	}
	return r.managers[id]
}

func (r *channelRegistry) webhook(w http.ResponseWriter, req *http.Request) {
	platform := req.PathValue("platform")
	if platform != "telegram" && platform != "feishu" {
		http.NotFound(w, req)
		return
	}
	r.mu.Lock()
	manager := r.managers[channelKey{platform, req.PathValue("address")}]
	r.mu.Unlock()
	if manager == nil {
		http.NotFound(w, req)
		return
	}
	manager.Webhook(w, req, platform)
}

func (r *channelRegistry) Status(address, platform string) channel.Status {
	r.mu.Lock()
	m := r.managers[channelKey{platform, address}]
	r.mu.Unlock()
	if m == nil {
		return channel.Status{State: "off"}
	}
	return m.Status(platform)
}

func (r *channelRegistry) RunningCount(botID string) int64 {
	var count int64
	rows, err := sqlc.New(r.db).ListBotChannels(r.ctx, botID)
	if err != nil {
		return 0
	}
	for _, c := range rows {
		if r.Status(c.Address, c.Platform).State == "running" {
			count++
		}
	}
	return count
}

func (r *channelRegistry) reactionIntake(botID, peer, id string, source session.ChannelContext) {
	r.mu.Lock()
	platform, _, _ := strings.Cut(peer, ":")
	m := r.managers[channelKey{platform, botID}]
	r.mu.Unlock()
	if m != nil {
		m.TrackReaction(peer, id, source)
	}
}

func (r *channelRegistry) reactionAdmission(botID, peer, id string, sub *engine.Submission) {
	r.mu.Lock()
	platform, _, _ := strings.Cut(peer, ":")
	m := r.managers[channelKey{platform, botID}]
	r.mu.Unlock()
	if m != nil {
		m.ReactionAdmission(peer, id, sub)
	}
}

func (r *channelRegistry) Notify(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Each manager reads only its platform and address.
	for _, manager := range r.managers {
		manager.Notify(key)
	}
}

func (r *channelRegistry) Close() {
	r.mu.Lock()
	managers := make([]*botChannels, 0, len(r.managers))
	for _, manager := range r.managers {
		managers = append(managers, manager)
	}
	r.mu.Unlock()
	// Bots can notify the registry while they finish an in-flight message.
	for _, manager := range managers {
		manager.Close()
	}
}
