package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"uuid"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

const MainKey = "main"

// A channel key names only the communication entry: Main or a chat. Children,
// forks, Task deliveries, Dreams and Automations all use ordinary chat keys.
const sessionPrefix = "chat:"

func entry(key string) bool {
	return key == MainKey || strings.HasPrefix(key, sessionPrefix)
}

// Writable reports whether users and the Bot write to c directly. A Dream or
// an Automation that owns a Session writes to it alone.
func Writable(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (bool, error) {
	if !entry(c.ChannelKey) {
		return false, nil
	}
	o, err := q.GetSessionOwner(ctx, c.ID)
	return err == nil && o.DreamID == "" && o.AutomationID == "", err
}

// inDream reports whether a Dream owns c. A Dream reads chats and edits memory only.
func inDream(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (bool, error) {
	o, err := q.GetSessionOwner(ctx, c.ID)
	return o.DreamID != "", err
}

// Create reuses an empty Session without opening an execution context or requiring a model.
func (s *Service) Create(ctx context.Context, botID string) (Session, error) {
	key := sessionPrefix + uuid.NewV7().String()
	c, err := s.q.EnsureEmptySession(ctx, sqlc.EnsureEmptySessionParams{
		BotID: botID, ChannelKey: key, CreatedAt: s.now().UnixMilli(),
	})
	if err != nil {
		return Session{}, err
	}
	if c.ChannelKey == key {
		s.Changes.Publish(change.TopicSessions)
	}
	return s.Get(ctx, botID, c.ID)
}

var ErrSessionBusy = errors.New("the timeline is busy; wait for its replies before clearing context")
var ErrResetID = errors.New("the reset ID belongs to another input")

// ExistingMain reads the main conversation without creating one.
func (s *Service) ExistingMain(ctx context.Context, botID string) (*Session, error) {
	row, err := s.q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{BotID: botID, ChannelKey: MainKey})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	main, err := s.Get(ctx, botID, row.ID)
	if err != nil {
		return nil, err
	}
	return &main, nil
}

// Main creates only the control record. The execution conversation opens on first use.
func (s *Service) Main(ctx context.Context, botID string) (Session, error) {
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return Session{}, err
	}
	c, err := s.q.EnsureSession(ctx, sqlc.EnsureSessionParams{
		BotID: botID, ChannelKey: MainKey, Title: bot.Name, CreatedAt: s.now().UnixMilli(),
	})
	if err != nil {
		return Session{}, err
	}
	return s.Get(ctx, botID, c.ID)
}

// Clear stores a reset only when both owners are idle. Delivery cannot pass this check. A
// handoff is the first message of the new context; it does not start a run.
func (s *Service) Clear(ctx context.Context, botID string, sessionID int64, requestID, origin, handoff string) error {
	channel := isChannelOrigin(origin)
	if channel {
		if err := s.checkChannelPeer(origin); err != nil {
			return err
		}
		if s.channelPolicy.CheckCommandIn == nil {
			return ErrChannelUnauthorized
		}
	}
	unlock, err := s.lockSession(ctx, sessionID)
	if err != nil {
		return err
	}
	defer unlock()
	c, err := s.Get(ctx, botID, sessionID)
	if err != nil {
		return err
	}
	if !c.Writable {
		return ErrNotFound
	}
	if sub, err := s.q.GetSubmission(ctx, requestID); err == nil {
		if sub.SessionID != sessionID || sub.Source != db.SourceReset || sub.Content != handoff {
			return ErrResetID
		}
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if c.Busy || s.leaseUntil.Load() != 0 {
		return ErrSessionBusy
	}
	if c.ExecutionID != 0 {
		if err := s.engine.CheckIdle(ctx, engine.Ref{BotID: botID, ID: c.ExecutionID}); err != nil {
			if errors.Is(err, engine.ErrBusy) {
				return ErrSessionBusy
			}
			return err
		}
	}
	err = func() error {
		s.admissionMu.RLock()
		defer s.admissionMu.RUnlock()
		if s.leaseUntil.Load() != 0 {
			return ErrSessionBusy
		}
		// Take the writer before reading. Input and session result inserts use the same SQLite writer.
		// Native calls run after this transaction so settlement can acquire the writer.
		tx, q, err := s.writeTransaction(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if channel {
			if err := s.checkChannelCommand(ctx, q, strings.TrimPrefix(requestID, "channel:"), botID, sessionID); err != nil {
				return err
			}
		}
		if err := db.SessionBotExists(ctx, q, sessionID); err != nil {
			return err
		}
		pending, err := q.CountPendingSession(ctx, sessionID)
		if err != nil {
			return err
		}
		if pending != 0 {
			return ErrSessionBusy
		}
		created, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ID: requestID, SessionID: sessionID, Content: handoff, Attachments: "null", Origin: origin, Source: db.SourceReset, CreatedAt: s.now().UnixMilli(),
		})
		if err != nil {
			return err
		}
		if created == 0 {
			return ErrResetID
		}
		if err := q.DismissQuestions(ctx, sqlc.DismissQuestionsParams{SessionID: sessionID, Now: sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}}); err != nil {
			return err
		}
		if err := q.CancelPendingQuestionOutboxBySession(ctx, sessionID); err != nil {
			return err
		}
		if _, err := q.CancelMonitorsBySession(ctx, sqlc.CancelMonitorsBySessionParams{
			SessionID: sessionID,
			UpdatedAt: s.now().UnixMilli(),
		}); err != nil {
			return err
		}
		if c.ChannelKey == MainKey && s.discardStagedIn != nil {
			if err := s.discardStagedIn(ctx, q, botID); err != nil {
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return err
	}

	s.activityChanged()
	s.signal(sessionID)
	if c.ChannelKey == MainKey && s.notify != nil {
		s.notify(MainKey)
	}
	s.deliverSession(ctx, sessionID, requestID)
	return nil
}

// ErrSettingsForbidden is a settings change for a session that takes no input and is not an automation.
var ErrSettingsForbidden = errors.New("this session is read-only; its model cannot change")

// SetSession replaces the settings that the session overrides. The next message of the session uses them.
func (s *Service) SetSession(ctx context.Context, botID string, sessionID int64, c Settings) error {
	return s.setSession(ctx, botID, sessionID, func(Settings) Settings { return c })
}

// SettingsInput changes only the supplied session overrides.
type SettingsInput struct {
	Provider      *string `json:"provider,omitempty"`
	ModelID       *string `json:"modelId,omitempty"`
	ThinkingLevel *string `json:"thinkingLevel,omitempty"`
	AcpMode       *string `json:"acpMode,omitempty"`
}

// PatchSession updates the supplied overrides for the next message of the session.
func (s *Service) PatchSession(ctx context.Context, botID string, sessionID int64, input SettingsInput) error {
	return s.setSession(ctx, botID, sessionID, func(c Settings) Settings {
		if input.Provider != nil {
			c.Provider = *input.Provider
			if c.Provider == "" && input.ModelID == nil {
				c.ModelID = ""
			}
		}
		if input.ModelID != nil {
			c.ModelID = *input.ModelID
		}
		if input.ThinkingLevel != nil {
			c.ThinkingLevel = *input.ThinkingLevel
		}
		if input.AcpMode != nil {
			c.AcpMode = *input.AcpMode
		}
		return c
	})
}

func (s *Service) setSession(ctx context.Context, botID string, sessionID int64, update func(Settings) Settings) error {
	unlock, err := s.lockSession(ctx, sessionID)
	if err != nil {
		return err
	}
	defer unlock()
	release, err := s.enterNative(botID)
	if err != nil {
		return fmt.Errorf("%w: %w", engine.ErrBusy, err)
	}
	defer release()
	// One rule with SetProject: a session that accepts input accepts settings. Automation sessions
	// take no input but keep their own model for the next run.
	session, err := botSession(ctx, s.q, botID, sessionID)
	if err != nil {
		return err
	}
	if dreaming, err := inDream(ctx, s.q, session); err != nil {
		return err
	} else if dreaming || !entry(session.ChannelKey) {
		return ErrSettingsForbidden
	}
	c := update(Settings{Provider: session.ModelProvider, ModelID: session.ModelID, ThinkingLevel: session.ThinkingLevel, AcpMode: session.AcpMode})
	if s.checkSettings != nil {
		if err := s.checkSettings(ctx, c); err != nil {
			return err
		}
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := q.SetSessionSettings(ctx, sqlc.SetSessionSettingsParams{
		ModelProvider: c.Provider, ModelID: c.ModelID, ThinkingLevel: c.ThinkingLevel, AcpMode: c.AcpMode, ID: sessionID, BotID: botID,
	}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.Changes.Publish(change.TopicSessions, change.TopicBoard, change.TopicAutomations)
	return nil
}
