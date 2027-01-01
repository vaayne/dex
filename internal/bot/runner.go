package bot

import (
	"context"

	"github.com/vaayne/dex/internal/db"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func (s *Service) writableBot(ctx context.Context, id string) (sqlc.Bot, error) {
	if err := db.CheckBotWrite(ctx, s.q, id); err != nil {
		return sqlc.Bot{}, err
	}

	return s.q.GetBot(ctx, id)
}

func (s *Service) saveSettings(ctx context.Context, old sqlc.Bot, p sqlc.UpdateBotSettingsParams) error {
	if err := s.q.UpdateBotSettings(ctx, p); err != nil {
		return err
	}
	if p.Avatar != AvatarUpload {
		if err := s.q.DeleteBotAvatarImage(ctx, old.ID); err != nil {
			return err
		}
	}
	s.Changes.Publish(change.TopicBots, change.TopicSessions, change.TopicBoard, change.TopicAutomations)
	return nil
}
