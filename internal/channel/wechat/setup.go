package wechat

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"uuid"

	"github.com/vaayne/dex/internal/channel"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

var (
	ErrInvalid         = errors.New("invalid settings")
	ErrCredentialInUse = errors.New("channel credential already in use")
	verifyDigits       = regexp.MustCompile(`^[0-9]{1,16}$`)
)

// Wechat is the public account view. Credentials and runtime tokens stay private.
type Wechat struct {
	Enabled bool           `json:"enabled"`
	BotID   string         `json:"botId,omitempty"`
	Owner   string         `json:"owner,omitempty"`
	Status  channel.Status `json:"status"`
}

type loginSession struct {
	id        string
	login     *qrLogin
	confirmed LoginView
}

// SetupService owns saved settings and in-flight QR logins for WeChat.
// The app shares mu with the channel coordinator. Locked methods require that lock.
type SetupService struct {
	q        *sqlc.Queries
	db       *sql.DB
	mu       *sync.Mutex
	options  Options
	onChange func(string, *Config)
	status   func(string) channel.Status
	sessions map[string]*loginSession
}

// NewSetup connects storage, the settings lock, and the runtime callbacks.
func NewSetup(q *sqlc.Queries, conn *sql.DB, mu *sync.Mutex, options Options, onChange func(string, *Config), status func(string) channel.Status) *SetupService {
	return &SetupService{q: q, db: conn, mu: mu, options: options, onChange: onChange, status: status, sessions: make(map[string]*loginSession)}
}

// Config returns the saved account, or nil when WeChat is off.
func (s *SetupService) Config(ctx context.Context, channelID string) (*Config, error) {
	row, err := s.q.GetWechatSettings(ctx, channelID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cfg := &Config{ChannelID: channelID, Token: row.Token, BaseURL: row.BaseUrl, BotID: row.WechatBotID, Owner: row.Owner}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// View returns the public account and runtime status.
func (s *SetupService) View(ctx context.Context, channelID string) (Wechat, error) {
	view := Wechat{Status: channel.Status{State: "off"}}
	cfg, err := s.Config(ctx, channelID)
	if err != nil {
		return view, err
	}
	if cfg != nil {
		view.Enabled = true
		view.BotID = cfg.BotID
		view.Owner = cfg.Owner
	}
	if s.status != nil {
		view.Status = s.status(channelID)
	}
	return view, nil
}

// State returns the runtime state and pairing flag without provider error text.
func (s *SetupService) State(ctx context.Context, channelID string) (state string, paired bool, err error) {
	view, err := s.View(ctx, channelID)
	return view.Status.State, view.Enabled, err
}

// FingerprintLocked detects changes to credentials or QR login before approval.
func (s *SetupService) FingerprintLocked(ctx context.Context, channelID string) ([sha256.Size]byte, error) {
	row, err := s.q.GetWechatSettings(ctx, channelID)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	var id string
	var confirmed bool
	if session := s.sessions[channelID]; session != nil {
		id, confirmed = session.id, session.confirmed.ID != ""
	}
	encoded, err := json.Marshal([]any{row, id, confirmed})
	return sha256.Sum256(encoded), err
}

// Begin replaces a temporary QR session. No credential is stored yet.
func (s *SetupService) Begin(ctx context.Context, channelID string) (LoginView, error) {
	session := &loginSession{id: uuid.NewV7().String()}
	s.mu.Lock()
	s.sessions[channelID] = session
	s.mu.Unlock()
	login, view, err := beginLogin(ctx, session.id, s.options)
	if err != nil {
		return view, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions[channelID] != session {
		return view, fmt.Errorf("%w: WeChat login was replaced", ErrInvalid)
	}
	if _, err := db.ChannelTarget(ctx, s.q, channelID, "wechat"); err != nil {
		return view, err
	}
	session.login = login
	return view, nil
}

// Poll saves credentials only if the same session is still current after polling.
func (s *SetupService) Poll(ctx context.Context, channelID, id, code string) (LoginView, error) {
	if code != "" && !verifyDigits.MatchString(code) {
		return LoginView{}, fmt.Errorf("%w: enter the digits shown on your phone", ErrInvalid)
	}
	s.mu.Lock()
	session := s.sessions[channelID]
	if session == nil || id != session.id {
		s.mu.Unlock()
		return LoginView{}, fmt.Errorf("%w: start a new WeChat login", ErrInvalid)
	}
	if session.confirmed.ID != "" {
		view := session.confirmed
		_, err := db.ChannelTarget(ctx, s.q, channelID, "wechat")
		s.mu.Unlock()
		return view, err
	}
	login := session.login
	s.mu.Unlock()
	if login == nil {
		return LoginView{}, fmt.Errorf("%w: start a new WeChat login", ErrInvalid)
	}

	// Take the login lock first. A remote poll must never delay the settings lock.
	login.mu.Lock()
	defer login.mu.Unlock()
	view, err := login.pollLocked(ctx, code)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions[channelID] != session {
		return LoginView{}, fmt.Errorf("%w: WeChat login was replaced", ErrInvalid)
	}
	if err != nil {
		return view, err
	}
	if _, err := db.ChannelTarget(ctx, s.q, channelID, "wechat"); err != nil {
		return view, err
	}
	if login.candidate == nil {
		return view, nil
	}
	if err := s.activateLocked(ctx, channelID, login.candidate); err != nil {
		return view, err
	}
	// Keep confirmation available for a retry, without retaining a live login.
	view = login.confirmLocked()
	session.login, session.confirmed = nil, view
	return view, nil
}

func (s *SetupService) activateLocked(ctx context.Context, channelID string, cfg *Config) error {
	cfg.ChannelID = channelID
	previous, err := s.Config(ctx, channelID)
	if err != nil {
		return err
	}
	// Join old requests before resetting runtime state shared with the replacement.
	s.onChange(channelID, nil)
	if err := db.WriteActiveChannel(ctx, s.db, channelID, "wechat", func(q *sqlc.Queries) error {
		owner, err := q.WechatCredentialOwner(ctx, cfg.BotID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && owner.ID != channelID {
			return fmt.Errorf("%w: wechat is used by %q (channel %s)", ErrCredentialInUse, owner.Name, owner.ID)
		}
		if err := q.SetWechatSettings(ctx, sqlc.SetWechatSettingsParams{ChannelID: channelID, Token: cfg.Token, BaseUrl: cfg.BaseURL, WechatBotID: cfg.BotID, Owner: cfg.Owner}); err != nil {
			return err
		}
		if _, err := q.EnsureWechatRuntime(ctx, sqlc.EnsureWechatRuntimeParams{ChannelID: channelID, Owner: cfg.Owner}); err != nil {
			return err
		}
		return q.SetWechatPause(ctx, sqlc.SetWechatPauseParams{ChannelID: channelID, Owner: cfg.Owner, PauseUntil: 0})
	}); err != nil {
		if previous != nil && db.CanStartChannel(ctx, s.q, channelID, "wechat") {
			s.onChange(channelID, previous)
		}
		return err
	}
	if db.CanStartChannel(ctx, s.q, channelID, "wechat") {
		s.onChange(channelID, cfg)
	}
	return nil
}

// Delete stops the bot, forgets credentials, and invalidates any QR poll in flight.
func (s *SetupService) Delete(ctx context.Context, channelID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.DisconnectLocked(ctx, channelID)
}

// DisconnectLocked removes credentials after it stops the runtime.
func (s *SetupService) DisconnectLocked(ctx context.Context, channelID string) error {
	s.CancelLoginLocked(channelID)
	previous, err := s.Config(ctx, channelID)
	if err != nil {
		return err
	}
	s.onChange(channelID, nil)
	if err := db.WriteActiveChannel(ctx, s.db, channelID, "wechat", func(q *sqlc.Queries) error {
		return q.DeleteWechatSettings(ctx, channelID)
	}); err != nil {
		if previous != nil && db.CanStartChannel(ctx, s.q, channelID, "wechat") {
			s.onChange(channelID, previous)
		}
		return err
	}
	return nil
}

// CancelLoginLocked invalidates responses from remote calls already in flight.
func (s *SetupService) CancelLoginLocked(channelID string) {
	delete(s.sessions, channelID)
}

// StopLocked cancels login and stops the runtime without changing saved settings.
func (s *SetupService) StopLocked(channelID string) {
	s.CancelLoginLocked(channelID)
	s.onChange(channelID, nil)
}

// PrepareStartLocked loads settings before the coordinator starts any channel.
// The returned function requires the same lock and rechecks the destination before starting.
func (s *SetupService) PrepareStartLocked(ctx context.Context, channelID string) (func(context.Context), error) {
	if _, err := db.ChannelTarget(ctx, s.q, channelID, "wechat"); err != nil {
		return nil, err
	}
	cfg, err := s.Config(ctx, channelID)
	if err != nil {
		return nil, err
	}
	return func(startCtx context.Context) {
		if cfg == nil || db.CanStartChannel(startCtx, s.q, channelID, "wechat") {
			s.onChange(channelID, cfg)
		}
	}, nil
}
