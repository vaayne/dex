package pairing

import "github.com/vaayne/dex/internal/db/sqlc"

// Stop only the channels selected by the deletion transaction.
func (s *Service) StopChannels(channels []sqlc.ListBotChannelsRow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range channels {
		switch c.Platform {
		case "telegram":
			s.telegram.StopLocked(c.Address)
		case "feishu":
			s.feishu.StopLocked(c.Address)
		case "wechat":
			s.wechat.StopLocked(c.Address)
		}
	}
}
