package pairing

import "github.com/vaayne/dex/internal/db/sqlc"

// Stop only the channels selected by the deletion transaction.
func (s *Service) StopChannels(channels []sqlc.ListBotChannelsRow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range channels {
		switch c.Platform {
		case "telegram":
			s.telegram.StopLocked(c.ID)
		case "feishu":
			s.feishu.StopLocked(c.ID)
		case "wechat":
			s.wechat.StopLocked(c.ID)
		}
	}
}
