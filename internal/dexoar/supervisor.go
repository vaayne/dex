package dexoar

import (
	"context"
	"sync"
	"time"
)

// Supervisor lazily starts a dex-oar daemon, serializes concurrent startup,
// restarts after crashes, and optionally stops the daemon when idle.
type Supervisor struct {
	cfg Config

	mu       sync.Mutex
	client   *Client
	starting chan struct{}
	closed   bool
}

// NewSupervisor returns a Supervisor using cfg for each daemon launch.
func NewSupervisor(cfg Config) *Supervisor {
	return &Supervisor{cfg: cfg}
}

// Client returns a running Client, starting or restarting the daemon as needed.
func (s *Supervisor) Client(ctx context.Context) (*Client, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil, ErrClosed
		}
		if s.client != nil {
			select {
			case <-s.client.Done():
				s.client = nil
			default:
				client := s.client
				client.touch()
				s.mu.Unlock()
				return client, nil
			}
		}
		if s.starting != nil {
			wait := s.starting
			s.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		wait := make(chan struct{})
		s.starting = wait
		s.mu.Unlock()

		client, err := Start(ctx, s.cfg)

		s.mu.Lock()
		s.starting = nil
		close(wait)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		if s.closed {
			s.mu.Unlock()
			_ = client.Close()
			return nil, ErrClosed
		}
		s.client = client
		client.touch()
		idle := s.cfg.IdleTimeout
		s.mu.Unlock()

		if idle > 0 {
			go s.reapIdle(client, idle)
		}
		return client, nil
	}
}

func (s *Supervisor) reapIdle(client *Client, timeout time.Duration) {
	interval := max(min(timeout/4, time.Second), 20*time.Millisecond)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-client.Done():
			return
		case <-ticker.C:
			s.mu.Lock()
			if s.closed || s.client != client {
				s.mu.Unlock()
				return
			}
			if !client.isIdle(timeout) {
				s.mu.Unlock()
				continue
			}
			s.client = nil
			s.mu.Unlock()
			_ = client.Close()
			return
		}
	}
}

// Running reports whether a live daemon client is currently managed by the supervisor.
func (s *Supervisor) Running() bool {
	s.mu.Lock()
	client := s.client
	s.mu.Unlock()
	if client == nil {
		return false
	}
	select {
	case <-client.Done():
		return false
	default:
		return true
	}
}

// Close shuts down the managed daemon (if running) and prevents future starts.
func (s *Supervisor) Close() error {
	s.mu.Lock()
	s.closed = true
	client := s.client
	s.client = nil
	s.mu.Unlock()
	if client != nil {
		return client.Close()
	}
	return nil
}
