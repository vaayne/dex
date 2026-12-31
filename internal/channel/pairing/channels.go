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
	ProjectIDs map[string]string `json:"projectIds"`
	Feishu     feishu.Feishu     `json:"feishu"`
	Telegram   telegram.Telegram `json:"telegram"`
	Wechat     wechat.Wechat     `json:"wechat"`
}

func (s *Service) Channels(ctx context.Context, botID string) (Channels, error) {
	tg, err := s.telegram.View(ctx, botID)
	if err != nil {
		return Channels{}, err
	}
	wx, err := s.wechat.View(ctx, botID)
	if err != nil {
		return Channels{}, err
	}
	fs, err := s.feishu.View(ctx, botID)
	if err != nil {
		return Channels{}, err
	}
	targets, err := s.q.ListChannelTargets(ctx, botID)
	if err != nil {
		return Channels{}, err
	}
	ids := map[string]string{}
	for _, t := range targets {
		ids[t.Platform] = t.ProjectID.String
	}
	return Channels{ProjectIDs: ids, Telegram: tg, Wechat: wx, Feishu: fs}, nil
}

func (s *Service) SetChannelTarget(ctx context.Context, owner, platform, project string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch platform {
	case "telegram", "wechat", "feishu":
	default:
		return db.ErrChannelTarget
	}
	if project != "" {
		if _, err := db.ProjectChannelMain(ctx, s.q, project); err != nil {
			return err
		}
	}
	previous, _, err := db.ChannelTarget(ctx, s.q, owner, platform)
	inactive := errors.Is(err, db.ErrChannelTarget)
	if err != nil && !inactive {
		return err
	}
	if previous.ProjectID.String == project {
		return nil
	}
	if err := s.q.SetChannelTarget(ctx, sqlc.SetChannelTargetParams{BotID: owner, Platform: platform, ProjectID: sql.NullString{String: project, Valid: project != ""}}); err != nil {
		return err
	}
	maps.DeleteFunc(s.channelApprovals, func(_ string, a channelApproval) bool { return a.BotID == owner })
	switch platform {
	case "feishu":
		s.feishu.CancelRegistrationLocked(owner)
	case "wechat":
		s.wechat.CancelLoginLocked(owner)
	}
	if inactive {
		return s.startLocked(ctx, owner, platform)
	}
	return nil
}

// Start keeps the settings UI available when one Project Main has become invalid.
func (s *Service) Start(ctx context.Context, owner string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		if err := s.startLocked(ctx, owner, platform); errors.Is(err, db.ErrChannelTarget) {
			slog.WarnContext(ctx, "channel disabled until its destination is changed", "bot", owner, "platform", platform)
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
