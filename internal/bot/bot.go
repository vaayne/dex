// Package bot owns bot settings and activity.
package bot

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/prompts"
	"github.com/vaayne/dex/internal/runner"
)

// ErrInvalid means that a requested bot change is invalid.
var ErrInvalid = errors.New("invalid settings")

// ErrNotFound means that the bot does not exist.
var ErrNotFound = errors.New("bot not found")
var thinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

// Workdir selects a Runner and a path together.
type Workdir struct {
	RunnerID string `json:"runnerId"`
	Path     string `json:"path"`
}

// SaveOptions selects the optional settings that a put request supplied.
type SaveOptions struct {
	SetContextWindow bool
	KeepModelLevel   bool
	KeepInstructions bool
	SetAvatar        bool
}

// Service owns bot settings and activity.
type Service struct {
	WakeConvertedInputs func()
	RefreshConverted    func(context.Context, string, []int64) error
	HoldIdle            func(context.Context, string) (func(), error)
	q                   *sqlc.Queries
	resolveModel        func(context.Context, string, string, string) (string, error)
	db                  *sql.DB
	Changes             *change.Broker // Set before use.
	RunningChannelCount func(string) int64
	ResolveWorkdirPath  pathResolver
	mu                  *sync.Mutex // shared with channel settings by app
}

// New connects storage, the shared channel lock, and model validation.
func New(q *sqlc.Queries, conn *sql.DB, mu *sync.Mutex, resolveModel func(context.Context, string, string, string) (string, error)) *Service {
	return &Service{q: q, db: conn, mu: mu, resolveModel: resolveModel}
}

// Activity summarizes one bot for the bot list.
type Activity struct {
	MainSessionID      int64 `json:"mainSessionId,omitzero"`
	AutomationFailed   bool  `json:"automationFailed"`
	ActiveSessions     int64 `json:"activeSessions"`
	RunningChannels    int64 `json:"runningChannels"`
	EnabledAutomations int64 `json:"enabledAutomations"`
}

// Bot holds the settings of one bot. An empty ModelID means no model is chosen.
type Bot struct {
	SettingsReadOnly bool      `json:"settingsReadOnly,omitzero"`
	Activity         *Activity `json:"activity,omitzero"`
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Provider         string    `json:"provider"`
	ModelID          string    `json:"modelId"`
	ThinkingLevel    string    `json:"thinkingLevel"`
	FallbackProvider string    `json:"fallbackProvider"`
	FallbackModelID  string    `json:"fallbackModelId"`
	Instructions     string    `json:"instructions"`
	// Avatar is empty for the default Bloub avatar,
	// "bloub:plush:<shape>:<color>", "bloub:flat:<shape>:<color>", or "upload"
	// for an uploaded image. Unknown values use the default avatar.
	Avatar        string `json:"avatar"`
	ContextWindow *int   `json:"contextWindow,omitzero"`
	// InstructionsHash is the SHA-256 hex of Instructions, computed server-side
	// so non-HTTPS clients never need crypto.subtle.
	InstructionsHash string `json:"instructionsHash"`
	// TemplateID links a built-in Bot template. TemplateVersion is the applied
	// version (0 means linked without applying). TemplateLatestVersion,
	// TemplateCustomized, and TemplateUpdateAvailable describe the link against
	// the built-in catalog.
	TemplateID              string `json:"templateId,omitzero"`
	TemplateVersion         int    `json:"templateVersion,omitzero"`
	TemplateLatestVersion   int    `json:"templateLatestVersion,omitzero"`
	TemplateCustomized      bool   `json:"templateCustomized,omitzero"`
	TemplateUpdateAvailable bool   `json:"templateUpdateAvailable,omitzero"`
}

// Bot reads one bot.
func (s *Service) Bot(ctx context.Context, id string) (Bot, error) {
	row, err := s.q.GetBot(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Bot{}, ErrNotFound
	}
	if err != nil {
		return Bot{}, err
	}
	return s.settingsView(ctx, row)
}

func (s *Service) settingsView(ctx context.Context, row sqlc.Bot) (Bot, error) {
	b := botView(row)
	readOnly, err := db.IsCoordinator(ctx, s.q, row.ID)
	b.SettingsReadOnly = readOnly
	return b, err
}

func botView(row sqlc.Bot) Bot {
	var window *int
	if row.ContextWindow.Valid {
		window = new(int(row.ContextWindow.Int64))
	}
	b := Bot{
		ContextWindow: window,
		ID:            row.ID, Name: row.Name, Provider: row.ModelProvider, ModelID: row.ModelID,
		ThinkingLevel: row.ThinkingLevel, FallbackProvider: row.FallbackProvider, FallbackModelID: row.FallbackModelID,
		Instructions: row.Instructions, Avatar: row.Avatar,
	}
	applyTemplateView(&b, row, prompts.Templates())
	return b
}

// ListBots returns bots and their activity in creation order.
func (s *Service) ListBots(ctx context.Context) ([]Bot, error) {
	rows, err := s.q.ListBotActivity(ctx)
	if err != nil {
		return nil, err
	}
	bots := make([]Bot, len(rows))
	for i, row := range rows {
		bots[i], err = s.settingsView(ctx, row.Bot)
		if err != nil {
			return nil, err
		}
		current := Activity{
			MainSessionID: row.MainSessionID, AutomationFailed: row.AutomationFailed == 1,
			ActiveSessions: row.ActiveSessions, EnabledAutomations: row.EnabledAutomations,
		}
		if s.RunningChannelCount != nil {
			current.RunningChannels = s.RunningChannelCount(row.Bot.ID)
		}
		bots[i].Activity = &current
	}
	return bots, nil
}

// SaveBot changes one bot. An omitted window keeps the saved value.
func (s *Service) SaveBot(ctx context.Context, id string, a Bot, o SaveOptions) error {
	var oldRow sqlc.Bot
	err := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		var getErr error
		oldRow, getErr = s.writableBot(ctx, id)
		if errors.Is(getErr, sql.ErrNoRows) {
			return ErrNotFound
		}
		if getErr != nil {
			return getErr
		}
		if o.KeepModelLevel && a.Provider == oldRow.ModelProvider && a.ModelID == oldRow.ModelID {
			a.ThinkingLevel = oldRow.ThinkingLevel
		}
		if o.KeepInstructions {
			a.Instructions = oldRow.Instructions
		}
		if !o.SetAvatar {
			a.Avatar = oldRow.Avatar
		}
		var cleanErr error
		a, cleanErr = s.cleanBot(ctx, id, &oldRow, a)
		if cleanErr != nil {
			return cleanErr
		}
		window := oldRow.ContextWindow
		if o.SetContextWindow {
			window = sql.NullInt64{}
			if a.ContextWindow != nil {
				window = sql.NullInt64{Int64: int64(*a.ContextWindow), Valid: true}
			}
		}
		if err := s.saveSettings(ctx, oldRow, sqlc.UpdateBotSettingsParams{
			ContextWindow: window,
			ModelProvider: a.Provider, ModelID: a.ModelID, ThinkingLevel: a.ThinkingLevel,
			FallbackProvider: a.FallbackProvider, FallbackModelID: a.FallbackModelID,
			Instructions: a.Instructions, Avatar: a.Avatar, ID: id, Name: a.Name,
		}); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return err
	}
	return nil
}

// CreateBot stores a bot. Fields the patch omits come from the default bot.
// An optional TemplateID validates against the built-in catalog: omitted
// instructions copy the template, explicit instructions stay untouched.
func (s *Service) CreateBot(ctx context.Context, p Patch) (Bot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.withDefaults(ctx, p)
	if err != nil {
		return Bot{}, err
	}
	a := Bot{}
	applyPatch(&a, p)
	id := uuid.NewV7().String()
	if a, err = s.cleanBot(ctx, id, nil, a); err != nil {
		return Bot{}, err
	}
	var templateID string
	if p.TemplateID != nil {
		templateID = *p.TemplateID
	}
	tpl, linked, version, hash, err := templateColumnsForCreate(prompts.Templates(), templateID, p.Instructions)
	if err != nil {
		return Bot{}, err
	}
	if linked && p.Instructions == nil {
		a.Instructions = tpl.Instructions
	}
	row, err := s.q.CreateBot(ctx, sqlc.CreateBotParams{
		ID: id, Name: a.Name, ModelProvider: a.Provider, ModelID: a.ModelID,
		ThinkingLevel: a.ThinkingLevel, FallbackProvider: a.FallbackProvider, FallbackModelID: a.FallbackModelID,
		Instructions: a.Instructions, Avatar: a.Avatar, CreatedAt: time.Now().UnixMilli(),
		TemplateID: tpl.ID, TemplateVersion: int64(version), TemplateHash: hash,
	})
	if err == nil {
		s.Changes.Publish(change.TopicBots, change.TopicBoard)
	}
	return botView(row), err
}

// withDefaults fills the fields that p omits from the built-in default bot, so a new bot starts
// with its model, thinking level, and fallback model. A saved model that
// is no longer available is not copied.
func (s *Service) withDefaults(ctx context.Context, p Patch) (Patch, error) {
	row, err := s.q.GetBot(ctx, "default")
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return Patch{}, err
	}
	d := botView(row)
	usable := func(provider, id string) (bool, error) {
		if id == "" {
			return false, nil
		}
		_, err := s.resolveModel(ctx, provider, id, "")
		if errors.Is(err, engine.ErrModelsPending) {
			return false, err
		}
		return err == nil, nil
	}
	if p.Provider == nil && p.ModelID == nil {
		ok, err := usable(d.Provider, d.ModelID)
		if err != nil {
			return Patch{}, err
		}
		if ok {
			p.Provider, p.ModelID = &d.Provider, &d.ModelID
			if p.ThinkingLevel == nil {
				p.ThinkingLevel = &d.ThinkingLevel
			}
		}
	}
	if p.FallbackProvider == nil && p.FallbackModelID == nil && p.ModelID != nil && *p.ModelID != "" {
		ok, err := usable(d.FallbackProvider, d.FallbackModelID)
		if err != nil {
			return Patch{}, err
		}
		if ok {
			p.FallbackProvider, p.FallbackModelID = &d.FallbackProvider, &d.FallbackModelID
		}
	}
	return p, nil
}

func (s *Service) cleanBot(ctx context.Context, botID string, old *sqlc.Bot, a Bot) (Bot, error) {
	a.Name = strings.TrimSpace(a.Name)
	if n := utf8.RuneCountInString(a.Name); n < 1 || n > 40 {
		return a, fmt.Errorf("%w: name must have 1 to 40 characters", ErrInvalid)
	}
	if a.ThinkingLevel != "" && !slices.Contains(thinkingLevels, a.ThinkingLevel) {
		return a, fmt.Errorf("%w: unknown thinking level %q", ErrInvalid, a.ThinkingLevel)
	}
	a.Provider = strings.TrimSpace(a.Provider)
	a.ModelID = strings.TrimSpace(a.ModelID)
	if a.ModelID != "" {
		if old == nil || a.Provider != old.ModelProvider || a.ModelID != old.ModelID || a.ThinkingLevel != old.ThinkingLevel {
			provider, err := s.resolveModel(ctx, a.Provider, a.ModelID, a.ThinkingLevel)
			if err != nil {
				return a, err
			}
			a.Provider = provider
		}
	} else {
		a.Provider = ""
		a.ThinkingLevel = ""
	}
	a.FallbackProvider = strings.TrimSpace(a.FallbackProvider)
	a.FallbackModelID = strings.TrimSpace(a.FallbackModelID)
	if a.FallbackModelID != "" {
		if old == nil || a.FallbackProvider != old.FallbackProvider || a.FallbackModelID != old.FallbackModelID {
			provider, err := s.resolveModel(ctx, a.FallbackProvider, a.FallbackModelID, "")
			if err != nil {
				return a, err
			}
			a.FallbackProvider = provider
		}
	} else {
		a.FallbackProvider = ""
	}
	if a.FallbackModelID != "" && a.ModelID == "" {
		return a, fmt.Errorf("%w: choose a model before a fallback model", ErrInvalid)
	}
	hasUpload := false
	if old != nil && a.Avatar == AvatarUpload {
		var err error
		hasUpload, err = s.hasAvatarImage(ctx, botID)
		if err != nil {
			return a, err
		}
	}
	savedAvatar := ""
	if old != nil {
		savedAvatar = old.Avatar
	}
	avatar, err := cleanAvatar(a.Avatar, savedAvatar, hasUpload)
	if err != nil {
		return a, err
	}
	a.Avatar = avatar
	return a, nil
}

type pathResolver func(ctx context.Context, botID, runnerID, path string) (string, error)

func (resolve pathResolver) check(ctx context.Context, botID, runnerID, path string) (string, error) {
	if path == "" || resolve == nil {
		return path, nil
	}
	path, err := resolve(ctx, botID, runnerID, path)
	if errors.Is(err, runner.ErrInvalidPath) || errors.Is(err, runner.ErrUnavailable) {
		return "", fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return path, err
}

// Home returns the storage root for a bot in the resolved data directory.
func Home(dataDir, id string) string {
	return filepath.Join(dataDir, "agents", id)
}
