package app

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/vaayne/dex/internal/channel"
	"github.com/vaayne/dex/internal/channel/delivery"
	"github.com/vaayne/dex/internal/channel/feishu"
	"github.com/vaayne/dex/internal/channel/pairing"
	"github.com/vaayne/dex/internal/channel/telegram"
	telegrampolicy "github.com/vaayne/dex/internal/channel/telegram/policy"
	"github.com/vaayne/dex/internal/db/sqlc"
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
	if err := telegrampolicy.CheckCommandIn(ctx, q, source, botID, sessionID); err != nil {
		return err
	}
	command, err := q.GetChannelCommand(ctx, source)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // An ordinary input has no command receipt.
	}
	if err != nil {
		return err
	}
	// Revocation ends delivery even if the user pairs again before the effect acquires the writer.
	if command.DeliveredAt.Valid || command.BotID != botID {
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

//nolint:unparam // Test helper keeps botID explicit for callers.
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
