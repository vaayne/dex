package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

const MainKey = "main"

// A channel key names only the communication entry: Main or a chat. Children,
// forks, Task deliveries, Dreams and Automations all use ordinary chat keys.
const sessionPrefix = "chat:"

func NewChannelKey() string { return sessionPrefix + uuid.NewV7().String() }

// InDream reports whether a Dream owns c. A Dream reads chats and edits memory only.
func InDream(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (bool, error) {
	o, err := q.GetSessionOwner(ctx, c.ID)
	return o.DreamID != "", err
}

// Create reuses an empty Session without opening an execution context or requiring a model.
func (s *Service) Create(ctx context.Context, botID string) (Session, error) {
	c, created, err := CreateEmpty(ctx, s.q, "owner", botID, s.now())
	if err != nil {
		return Session{}, err
	}
	if created {
		s.Changes.Publish(change.TopicSessions)
	}
	return s.Get(ctx, botID, c.ID)
}

// CreateEmpty opens or reuses the user's empty Web Session.
func CreateEmpty(ctx context.Context, q *sqlc.Queries, user, botID string, now time.Time) (sqlc.Session, bool, error) {
	key := NewChannelKey()
	c, err := q.EnsureEmptySession(ctx, sqlc.EnsureEmptySessionParams{
		UserID: user,
		BotID:  botID, ChannelKey: key, CreatedAt: now.UnixMilli(),
	})
	return c, err == nil && c.ChannelKey == key, err
}

var ErrSessionBusy = errors.New("the timeline is busy; wait for its replies before clearing context")
var ErrResetID = errors.New("the reset ID belongs to another input")

// ExistingMain reads the main conversation without creating one.
func (s *Service) ExistingMain(ctx context.Context, botID string) (*Session, error) {
	row, err := s.q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{UserID: "owner", BotID: botID, ChannelKey: MainKey})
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
	if main, err := s.ExistingMain(ctx, botID); err != nil {
		return Session{}, err
	} else if main != nil {
		return *main, nil
	}
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return Session{}, err
	}
	c, err := s.q.EnsureSession(ctx, sqlc.EnsureSessionParams{
		UserID: "owner",
		BotID:  botID, ChannelKey: MainKey, Title: bot.Name, CreatedAt: s.now().UnixMilli(),
	})
	if err != nil {
		return Session{}, err
	}
	return s.Get(ctx, botID, c.ID)
}

// Clear stores a reset only when both owners are idle. Delivery cannot pass this check. A
// handoff is the first message of the new context; it does not start a run.
func (s *Service) admitAccountReset(parent context.Context, p sqlc.ListPendingSubmissionsRow) error {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	current, err := pendingInput(ctx, s.q, p.ID)
	if errors.Is(err, errInputSettled) {
		return nil
	}
	if err != nil {
		return err
	}
	conv, err := s.q.GetSession(ctx, current.SessionID)
	if err != nil {
		return err
	}
	if conv.AbortPending != 0 {
		return nil
	}
	if err := s.accountTasks.Clear(ctx, conv, p.ID, current.Content); err != nil {
		if errors.Is(err, engine.ErrBusy) {
			return nil
		}
		return s.accountTaskAdmissionError(parent, p.ID, err)
	}
	if err := s.markAdmitted(ctx, p.ID); err != nil {
		return err
	}
	return s.settle(parent, p.ID, engine.Outcome{Status: "done"})
}

func (s *Service) Clear(ctx context.Context, botID string, sessionID int64, requestID, origin, handoff string) error {
	if s.accountTasks != nil && s.accountTasks.Clear != nil {
		if isChannelOrigin(origin) && s.accountChannels == nil {
			return ErrChannelUnauthorized
		}
		conv, err := s.q.GetSession(ctx, sessionID)
		if err != nil {
			return err
		}
		if conv.BotID != botID {
			return ErrNotFound
		}
		if err := s.accountTasks.Clear(ctx, conv, requestID, handoff); err != nil {
			if errors.Is(err, engine.ErrBusy) {
				return ErrSessionBusy
			}
			return err
		}
		now := s.now().UnixMilli()
		tx, q, err := s.writeTransaction(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ID: requestID, SessionID: sessionID, Content: handoff, Attachments: "null", Origin: origin, Source: db.SourceReset, CreatedAt: now,
		}); err != nil {
			return err
		}
		if _, err := q.SettleSubmission(ctx, sqlc.SettleSubmissionParams{
			ID: requestID, Status: "done", SettledAt: sql.NullInt64{Int64: now, Valid: true},
		}); err != nil {
			return err
		}
		if err := q.DismissQuestions(ctx, sqlc.DismissQuestionsParams{SessionID: sessionID, Now: sql.NullInt64{Int64: now, Valid: true}}); err != nil {
			return err
		}
		if err := q.CancelPendingQuestionOutboxBySession(ctx, sessionID); err != nil {
			return err
		}
		if _, err := q.CancelMonitorsBySession(ctx, sqlc.CancelMonitorsBySessionParams{SessionID: sessionID, UpdatedAt: now}); err != nil {
			return err
		}
		return tx.Commit()
	}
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
	if isolatedEventSession(c.ChannelKey) {
		return eventScopeError()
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

// SetSession replaces the settings that the session overrides. The next message of the session uses them.
func (s *Service) SetSession(ctx context.Context, botID string, sessionID int64, c Settings) error {
	return s.setSession(ctx, botID, sessionID, func(Settings) Settings { return c })
}

// SettingsInput changes only the supplied session overrides.
type SettingsInput struct {
	Provider      *string `json:"provider,omitempty"`
	ModelID       *string `json:"modelId,omitempty"`
	ThinkingLevel *string `json:"thinkingLevel,omitempty"`
}

// PatchSession updates the supplied overrides for the next message of the session.
func (s *Service) PatchSession(ctx context.Context, botID string, sessionID int64, input SettingsInput) error {
	return s.setSession(ctx, botID, sessionID, input.Apply)
}

func (input SettingsInput) Apply(c Settings) Settings {
	if input.Provider != nil && *input.Provider != c.Provider || input.ModelID != nil && *input.ModelID != c.ModelID {
		c.ThinkingLevel = ""
	}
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
	return c
}

func sessionSettings(c sqlc.Session) Settings {
	return Settings{Provider: c.ModelProvider, ModelID: c.ModelID, ThinkingLevel: c.ThinkingLevel}
}

func (s *Service) resolveModelSettings(ctx context.Context, settings Settings) (Settings, error) {
	if s.resolveSettings == nil {
		return settings, nil
	}
	return s.resolveSettings(ctx, settings)
}

func saveSessionSettings(ctx context.Context, q *sqlc.Queries, c sqlc.Session, settings Settings) error {
	return q.SetSessionSettings(ctx, sqlc.SetSessionSettingsParams{
		ModelProvider: settings.Provider, ModelID: settings.ModelID, ThinkingLevel: settings.ThinkingLevel, ID: c.ID, BotID: c.BotID,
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
	session, err := s.nonDreamSession(ctx, botID, sessionID)
	if err != nil {
		return err
	}
	if isolatedEventSession(session.ChannelKey) {
		return eventScopeError()
	}
	previous := sessionSettings(session)
	c := update(previous)
	if c != previous {
		c, err = s.resolveModelSettings(ctx, c)
		if err != nil {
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
	if err := saveSessionSettings(ctx, q, session, c); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.Changes.Publish(change.TopicSessions, change.TopicBoard, change.TopicAutomations)
	return nil
}
