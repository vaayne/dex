package pairing

// StopChannels stops runtimes and pending setup after the Bot deletion commits.
func (s *Service) StopChannels(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.telegram.StopLocked(id)
	s.feishu.StopLocked(id)
	s.wechat.StopLocked(id)
}
