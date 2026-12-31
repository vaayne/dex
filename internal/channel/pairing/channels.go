// Package pairing coordinates channel settings changes across platforms.
package pairing

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"maps"
	"sync"

	"github.com/vaayne/dex/internal/channel/feishu"
	"github.com/vaayne/dex/internal/channel/telegram"
	"github.com/vaayne/dex/internal/channel/wechat"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

// Service owns cross-platform views, setting changes, and owner approvals.
type Service struct {
	q                *sqlc.Queries
	mu               *sync.Mutex
	telegram         *telegram.SetupService
	feishu           *feishu.SetupService
	wechat           *wechat.SetupService
	channelApprovals map[string]channelApproval // guarded by mu
}

// New connects the three setup services. All three must use mu for their settings lock.
func New(q *sqlc.Queries, mu *sync.Mutex, tg *telegram.SetupService, fs *feishu.SetupService, wx *wechat.SetupService) *Service {
	return &Service{q: q, mu: mu, telegram: tg, feishu: fs, wechat: wx, channelApprovals: make(map[string]channelApproval)}
}

// Channels holds the public settings and runtime state for one bot.
type Channels struct {
	BotMainSessionID int64             `json:"botMainSessionId"`
	ChannelIDs       map[string]string `json:"channelIds"`
	Feishu           feishu.Feishu     `json:"feishu"`
	Telegram         telegram.Telegram `json:"telegram"`
	Wechat           wechat.Wechat     `json:"wechat"`
}

func (s *Service) SetupChannel(ctx context.Context, mainID int64, platform string, create bool) (sqlc.Channel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.q.GetSetupChannel(ctx, sqlc.GetSetupChannelParams{MainID: mainID, Platform: platform})
	if !errors.Is(err, sql.ErrNoRows) || !create {
		return c, err
	}
	return s.q.CreateSetupChannel(ctx, sqlc.CreateSetupChannelParams{Platform: platform, MainID: mainID})
}

func (s *Service) Channels(ctx context.Context, mainID int64, setup string) (Channels, error) {
	ids, addresses := map[string]string{}, map[string]string{}
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		c, err := s.SetupChannel(ctx, mainID, platform, platform == setup)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return Channels{}, err
		}
		ids[platform], addresses[platform] = c.ID, c.Address
	}
	return s.settings(ctx, mainID, ids, addresses)
}

// Channel resolves the stable ID independently of the setup page and current destination.
func (s *Service) Channel(ctx context.Context, id string) (sqlc.Channel, error) {
	return s.q.GetChannel(ctx, id)
}

func (s *Service) ChannelSettings(ctx context.Context, id string) (Channels, error) {
	c, err := s.Channel(ctx, id)
	if err != nil {
		return Channels{}, err
	}
	return s.settings(ctx, 0, map[string]string{c.Platform: c.ID}, map[string]string{c.Platform: c.Address})
}

func (s *Service) settings(ctx context.Context, mainID int64, ids, addresses map[string]string) (Channels, error) {
	tg, err := s.telegram.View(ctx, addresses["telegram"])
	if err != nil {
		return Channels{}, err
	}
	wx, err := s.wechat.View(ctx, addresses["wechat"])
	if err != nil {
		return Channels{}, err
	}
	fs, err := s.feishu.View(ctx, addresses["feishu"])
	return Channels{BotMainSessionID: mainID, ChannelIDs: ids, Telegram: tg, Wechat: wx, Feishu: fs}, err
}

func (s *Service) List(ctx context.Context) ([]sqlc.ListChannelsRow, error) {
	return s.q.ListChannels(ctx)
}

var ErrChannelConflict = errors.New("channel changed; refresh the destination")

func (s *Service) SetChannelTarget(ctx context.Context, channelID string, version, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.q.GetChannel(ctx, channelID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.ErrChannelTarget
	}
	if err != nil {
		return err
	}
	if c.Version != version {
		return ErrChannelConflict
	}
	if c.TargetSessionID == id {
		_, err = db.ChannelTarget(ctx, s.q, c.Address, c.Platform)
		return err
	}
	old, err := s.q.GetSession(ctx, c.TargetSessionID)
	if err != nil {
		return err
	}
	changed, err := s.q.SetChannelTarget(ctx, sqlc.SetChannelTargetParams{ID: c.ID, Version: version, TargetSessionID: id})
	if err != nil {
		return err
	}
	if changed == 0 {
		return db.ErrChannelTarget
	}
	maps.DeleteFunc(s.channelApprovals, func(_ string, p channelApproval) bool {
		return (p.address == c.Address && p.target == c.Platform) || (p.address == "" && p.BotID == old.BotID && !old.ProjectID.Valid)
	})
	switch c.Platform {
	case "feishu":
		s.feishu.CancelRegistrationLocked(c.Address)
	case "wechat":
		s.wechat.CancelLoginLocked(c.Address)
	}
	return nil
}

func (s *Service) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	channels, err := s.q.ListChannels(ctx)
	if err != nil {
		return err
	}
	for _, c := range channels {
		if c.AccountID == "" {
			continue
		}
		if err := s.startLocked(ctx, c.Address, c.Platform); errors.Is(err, db.ErrChannelTarget) {
			slog.WarnContext(ctx, "channel disabled until its destination is changed", "channel", c.ID)
		} else if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) startLocked(ctx context.Context, owner, platform string) error {
	var start func(context.Context)
	var err error
	switch platform {
	case "telegram":
		start, err = s.telegram.PrepareStartLocked(ctx, owner)
	case "feishu":
		start, err = s.feishu.PrepareStartLocked(ctx, owner)
	case "wechat":
		start, err = s.wechat.PrepareStartLocked(ctx, owner)
	default:
		return db.ErrChannelTarget
	}
	if err != nil {
		return err
	}
	start(ctx)
	return nil
}
