// Package pairing coordinates channel settings changes across platforms.
package pairing

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"maps"
	"sync"
	"uuid"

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

func (s *Service) Create(ctx context.Context, platform string, mainID int64) (sqlc.Channel, error) {
	return s.q.CreateChannel(ctx, sqlc.CreateChannelParams{ID: uuid.New().String(), Platform: platform, TargetSessionID: mainID})
}

func (s *Service) Binding(ctx context.Context, id string) (sqlc.ListChannelsRow, error) {
	row, err := s.q.GetChannelBinding(ctx, id)
	return sqlc.ListChannelsRow(row), err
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
		_, err = db.ChannelTarget(ctx, s.q, c.ID, c.Platform)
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
		return (p.channelID == c.ID && p.target == c.Platform) || (p.channelID == "" && p.BotID == old.BotID && !old.ProjectID.Valid)
	})
	switch c.Platform {
	case "feishu":
		s.feishu.CancelRegistrationLocked(c.ID)
	case "wechat":
		s.wechat.CancelLoginLocked(c.ID)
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
		if err := s.startLocked(ctx, c.ID, c.Platform); errors.Is(err, db.ErrChannelTarget) {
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
