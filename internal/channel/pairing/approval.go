package pairing

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"maps"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

const (
	ChannelApprovalPath = "/channel-approvals/"
	channelApprovalTTL  = 10 * time.Minute
	maxChannelApprovals = 100
)

var ErrChannelApproval = errors.New("channel change is unavailable, expired, or already used")

// ChannelApproval is the server-owned review page data. It has no credentials.
type ChannelApproval struct {
	BotID, BotName, Description, Destination string
}

type channelApproval struct {
	ChannelApproval
	channelID   string
	peer        string
	caller      string
	session     int64
	operation   string
	target      string
	fingerprint [sha256.Size]byte
	expires     time.Time
}

func (s *Service) ChannelToolHandlers(sessions *session.Service) ChannelTools {
	return ChannelTools{
		Read: func(ctx context.Context, c engine.TaskContext, view, bot string) (any, error) {
			if _, err := sessions.ChannelToolCaller(ctx, c); err != nil {
				return nil, err
			}
			return s.channelToolRead(ctx, cmp.Or(bot, c.BotID), view)
		},
		Request: func(ctx context.Context, c engine.TaskContext, bot, op, target string) (any, error) {
			session, err := sessions.ChannelToolCaller(ctx, c)
			if err != nil {
				auditChannelMutation("denied", channelApproval{caller: c.BotID})
				return nil, err
			}
			return s.requestChannelChange(ctx, c.BotID, session, cmp.Or(bot, c.BotID), op, target)
		},
	}
}

func (s *Service) channelToolRead(ctx context.Context, id, view string) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if db.RequireBotExists(ctx, s.q, id) != nil {
		return nil, errors.New("bot is not available")
	}
	if view == "channel_notification_targets" {
		targets, err := s.notificationTargetsLocked(ctx, id)
		if err != nil {
			return nil, errors.New("cannot read notification destinations")
		}
		return targets, nil
	}
	rows, err := s.q.ListBotChannels(ctx, id)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"telegram": "off", "feishu": "off", "wechat": "off"}
	if view == "channel_pairing" {
		out = map[string]any{"telegram": false, "feishu": false, "wechat": false}
	}
	accounts := map[string]map[string]any{}
	for _, row := range rows {
		if row.AccountID == "" {
			continue
		}
		var state string
		var paired bool
		switch row.Platform {
		case "telegram":
			state, paired, err = s.telegram.State(ctx, row.ID)
		case "feishu":
			state, paired, err = s.feishu.State(ctx, row.ID)
		case "wechat":
			state, paired, err = s.wechat.State(ctx, row.ID)
		}
		if err != nil {
			return nil, errors.New("cannot read channel settings")
		}
		if accounts[row.Platform] == nil {
			accounts[row.Platform] = map[string]any{}
		}
		var value any = state
		if view == "channel_pairing" {
			value = paired
		}
		accounts[row.Platform][row.AccountID] = value
		out[row.Platform] = value
		if len(accounts[row.Platform]) > 1 {
			out[row.Platform] = accounts[row.Platform]
		}
	}
	return out, nil
}

// Platform-only changes are safe only when exactly one account matches.
func (s *Service) botAccount(ctx context.Context, id, platform string) (sqlc.ListBotChannelsRow, error) {
	rows, err := s.q.ListBotChannels(ctx, id)
	var match sqlc.ListBotChannelsRow
	if err != nil {
		return match, err
	}
	for _, row := range rows {
		if row.Platform != platform || row.AccountID == "" {
			continue
		}
		if match.ID != "" {
			return match, ErrChannelApproval
		}
		match = row
	}
	if match.ID == "" {
		return match, ErrChannelApproval
	}
	return match, nil
}

func (s *Service) requestChannelChange(ctx context.Context, caller string, session int64, id, op, target string) (_ any, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := channelApproval{caller: caller, session: session}
	defer func() {
		if err != nil {
			auditChannelMutation("denied", p)
		}
	}()
	switch op {
	case "disconnect", "revoke_pairing", "set_notification_target", "clear_notification_target":
		p.operation = op
	default:
		return nil, ErrChannelApproval
	}
	bot, err := s.q.GetBot(ctx, id)
	if err != nil {
		return nil, ErrChannelApproval
	}
	if err := db.CheckBotWrite(ctx, s.q, id); err != nil {
		return nil, err
	}
	p.BotName, p.BotID, p.target = bot.Name, bot.ID, target
	p.expires = time.Now().Add(channelApprovalTTL)
	switch op {
	case "disconnect", "revoke_pairing":
		if op == "revoke_pairing" && target != "telegram" && target != "feishu" {
			return nil, errors.New("only Telegram and Feishu support revoking pairing; disconnect WeChat instead")
		}
		account, err := s.botAccount(ctx, id, target)
		if err != nil {
			return nil, ErrChannelApproval
		}
		p.channelID = account.ID
		p.fingerprint, err = s.channelFingerprintLocked(ctx, p.channelID, target)
		if err != nil {
			return nil, ErrChannelApproval
		}
		p.Destination = target + " · " + account.AccountID
		p.Description = "Disconnect the channel and remove its saved credentials"
		if op == "revoke_pairing" {
			p.Description = "Revoke the current pairing and invalidate any pairing code"
		}
	case "set_notification_target":
		list, err := s.notificationTargetsLocked(ctx, id)
		if err != nil {
			return nil, ErrChannelApproval
		}
		for _, d := range list.Targets {
			if d.ID == target {
				p.Destination = d.ID
				p.peer = d.Peer
				break
			}
		}
		if p.Destination == "" {
			return nil, ErrChannelApproval
		}
		p.Description = "Set the primary notification destination"
	case "clear_notification_target":
		if target != "" {
			return nil, ErrChannelApproval
		}
		p.Description = "Clear the primary notification destination"
	}
	maps.DeleteFunc(s.channelApprovals, func(_ string, p channelApproval) bool { return !time.Now().Before(p.expires) })
	if len(s.channelApprovals) >= maxChannelApprovals {
		return nil, errors.New("too many pending channel changes; retry after they expire")
	}
	key := uuid.New().String()
	s.channelApprovals[key] = p
	return map[string]string{"status": "pending_owner_confirmation", "approvalPath": ChannelApprovalPath + key}, nil
}

// channelFingerprintLocked detects replacement of the account or pairing before approval.
// Only the hash stays in the pending request, and it never leaves control.
func (s *Service) channelFingerprintLocked(ctx context.Context, channelID, platform string) ([sha256.Size]byte, error) {
	switch platform {
	case "telegram":
		return s.telegram.FingerprintLocked(ctx, channelID)
	case "feishu":
		return s.feishu.FingerprintLocked(ctx, channelID)
	case "wechat":
		return s.wechat.FingerprintLocked(ctx, channelID)
	default:
		return [sha256.Size]byte{}, ErrChannelApproval
	}
}

func (s *Service) ChannelApproval(id string) (ChannelApproval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.channelApprovals[id]
	if !ok || !time.Now().Before(p.expires) {
		return ChannelApproval{}, ErrChannelApproval
	}
	return p.ChannelApproval, nil
}

// ConfirmChannelChange is called only by the owner surface. It takes no
// operation or target from the request. Consume the request before execution.
func (s *Service) ConfirmChannelChange(ctx context.Context, id string) (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.channelApprovals[id]
	delete(s.channelApprovals, id)
	defer func() {
		outcome := "applied"
		if err != nil {
			outcome = "denied"
		}
		auditChannelMutation(outcome, p)
	}()
	if !ok || !time.Now().Before(p.expires) {
		return ErrChannelApproval
	}
	conv, err := s.q.GetSession(ctx, p.session)
	if err != nil || conv.BotID != p.caller || conv.ParentID.Valid {
		return ErrChannelApproval
	}
	if dreaming, err := session.InDream(ctx, s.q, conv); err != nil || dreaming {
		return ErrChannelApproval
	}
	if db.RequireBotExists(ctx, s.q, p.caller) != nil || db.RequireBotExists(ctx, s.q, p.BotID) != nil {
		return ErrChannelApproval
	}
	if p.operation == "disconnect" || p.operation == "revoke_pairing" {
		account, err := s.botAccount(ctx, p.BotID, p.target)
		if err != nil || account.ID != p.channelID {
			return ErrChannelApproval
		}
		fingerprint, err := s.channelFingerprintLocked(ctx, p.channelID, p.target)
		if err != nil || fingerprint != p.fingerprint {
			return ErrChannelApproval
		}
	}
	if s.applyChannelChangeLocked(ctx, p) != nil {
		return ErrChannelApproval
	}
	return nil
}

func (s *Service) applyChannelChangeLocked(ctx context.Context, p channelApproval) error {
	switch p.operation {
	case "set_notification_target", "clear_notification_target":
		return s.setPrimaryNotificationTargetLocked(ctx, p.BotID, p.target, p.peer)
	case "disconnect":
		switch p.target {
		case "telegram":
			return s.telegram.DisconnectLocked(ctx, p.channelID)
		case "feishu":
			return s.feishu.DisconnectLocked(ctx, p.channelID)
		case "wechat":
			return s.wechat.DisconnectLocked(ctx, p.channelID)
		}
	case "revoke_pairing":
		switch p.target {
		case "telegram":
			return s.telegram.RevokePairingLocked(ctx, p.channelID)
		case "feishu":
			return s.feishu.RevokePairingLocked(ctx, p.channelID)
		}
	}
	return ErrChannelApproval
}

func auditChannelMutation(outcome string, p channelApproval) {
	slog.Info("channel tool mutation", "outcome", outcome, "operation", p.operation, "caller", p.caller, "session", p.session, "bot", p.BotID)
}
