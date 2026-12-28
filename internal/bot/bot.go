// Package bot owns bot settings and activity.
package bot

import (
	"cmp"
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
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
)

// ErrInvalid means that a requested bot change is invalid.
var ErrInvalid = errors.New("invalid settings")

// ErrRunnerBusy is a change of the bot's environment while sessions that follow it have
// queued input or running background commands.
var ErrRunnerBusy = errors.New("sessions that use the environment of the bot have queued input or running background commands")

// ErrNotFound means that the bot does not exist.
var ErrNotFound = errors.New("bot not found")

var thinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

// Workdir is the Runner and working directory of a Bot. An empty RunnerID is the built-in Local
// Runner, and an empty Path uses the Bot workspace of that Runner.
type Workdir struct {
	RunnerID string `json:"runnerId"`
	Path     string `json:"path"`
}

// SaveOptions selects the optional settings that a put request supplied.
type SaveOptions struct {
	SetMainInstructions, SetWorkInstructions bool
	SetContextWindow                         bool
	KeepModelLevel                           bool
	SetWorkdir                               bool
	SetAvatar                                bool
}

// Service owns bot settings and activity.
type Service struct {
	q                   *sqlc.Queries
	resolveModel        func(context.Context, string, string, string) (string, error)
	db                  *sql.DB
	Changes             *change.Broker // Set before use.
	RunningChannelCount func(string) int64
	// ResolvePath validates and normalizes a workdir path on the Runner of the bot. Set before use.
	ResolvePath     func(ctx context.Context, botID, runnerID, path string) (string, error)
	OnRunnerChanged func(ctx context.Context, botID, oldEnvID, oldSandboxID string)
	// ChangeRunner runs commit, the change of the default Runner of botID, with the
	// native work of the bot fenced. commit gets the pending input that may move, or nil.
	ChangeRunner func(ctx context.Context, botID string, commit func(movable map[string]bool) error) error
	mu           *sync.Mutex // shared with channel settings by app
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
	Activity         *Activity `json:"activity,omitzero"`
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Provider         string    `json:"provider"`
	ModelID          string    `json:"modelId"`
	ThinkingLevel    string    `json:"thinkingLevel"`
	FallbackProvider string    `json:"fallbackProvider"`
	FallbackModelID  string    `json:"fallbackModelId"`
	Instructions     string    `json:"instructions"`
	// Avatar is empty for the default Bloub avatar, "bloub:plush:<character>",
	// "bloub:plush:<shape>:<color>", "bloub:flat:<shape>:<color>", or "upload"
	// for an uploaded image. Existing legacy "mascot:<name>" values are preserved
	// when unchanged and mapped deterministically to Bloub presets.
	Avatar           string  `json:"avatar"`
	MainInstructions string  `json:"mainInstructions"`
	WorkInstructions string  `json:"workInstructions"`
	Workdir          Workdir `json:"workdir"`
	ContextWindow    *int    `json:"contextWindow,omitzero"`
}

// Bot reads one bot.
func (s *Service) Bot(ctx context.Context, id string) (Bot, error) {
	row, err := s.q.GetBot(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Bot{}, ErrNotFound
	}
	return botView(row), err
}

func botView(row sqlc.Bot) Bot {
	var window *int
	if row.ContextWindow.Valid {
		window = new(int(row.ContextWindow.Int64))
	}
	return Bot{
		ContextWindow: window,
		ID:            row.ID, Name: row.Name, Provider: row.ModelProvider, ModelID: row.ModelID,
		ThinkingLevel: row.ThinkingLevel, FallbackProvider: row.FallbackProvider, FallbackModelID: row.FallbackModelID,
		Instructions: row.Instructions, Avatar: row.Avatar, MainInstructions: row.MainInstructions, WorkInstructions: row.WorkInstructions, Workdir: Workdir{RunnerID: row.RunnerID, Path: row.Cwd},
	}
}

// ListBots returns bots and their activity in creation order.
func (s *Service) ListBots(ctx context.Context) ([]Bot, error) {
	rows, err := s.q.ListBotActivity(ctx)
	if err != nil {
		return nil, err
	}
	bots := make([]Bot, len(rows))
	for i, row := range rows {
		bots[i] = botView(row.Bot)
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

// SaveBot changes one bot. An omitted window or workdir keeps the saved value.
func (s *Service) SaveBot(ctx context.Context, id string, a Bot, o SaveOptions) error {
	var oldRow sqlc.Bot
	err := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		var getErr error
		oldRow, getErr = s.q.GetBot(ctx, id)
		if errors.Is(getErr, sql.ErrNoRows) {
			return ErrNotFound
		}
		if getErr != nil {
			return getErr
		}
		if o.KeepModelLevel && a.Provider == oldRow.ModelProvider && a.ModelID == oldRow.ModelID {
			a.ThinkingLevel = oldRow.ThinkingLevel
		}
		if !o.SetMainInstructions {
			a.MainInstructions = oldRow.MainInstructions
		}
		if !o.SetWorkInstructions {
			a.WorkInstructions = oldRow.WorkInstructions
		}
		if !o.SetWorkdir {
			a.Workdir = Workdir{RunnerID: oldRow.RunnerID, Path: oldRow.Cwd}
		}
		if !o.SetAvatar {
			a.Avatar = oldRow.Avatar
		}
		var cleanErr error
		a, cleanErr = s.cleanBot(ctx, id, &oldRow, a, true)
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
			Instructions: a.Instructions, Avatar: a.Avatar, MainInstructions: a.MainInstructions, WorkInstructions: a.WorkInstructions, RunnerID: a.Workdir.RunnerID, Cwd: a.Workdir.Path, ID: id, Name: a.Name,
		}); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return err
	}
	if oldRow.RunnerID != a.Workdir.RunnerID && s.OnRunnerChanged != nil {
		s.OnRunnerChanged(ctx, id, oldRow.RunnerID, oldRow.RunnerSandboxID)
	}
	return nil
}

// CreateBot stores a bot. Fields the patch omits come from the default bot.
func (s *Service) CreateBot(ctx context.Context, p Patch) (Bot, error) {
	return s.createBot(ctx, p, true)
}

func (s *Service) createBot(ctx context.Context, p Patch, owner bool) (Bot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.withDefaults(ctx, p)
	if err != nil {
		return Bot{}, err
	}
	a := Bot{}
	applyPatch(&a, p)
	id := uuid.NewV7().String()
	if a, err = s.cleanBot(ctx, id, nil, a, owner); err != nil {
		return Bot{}, err
	}
	row, err := s.q.CreateBot(ctx, sqlc.CreateBotParams{
		ID: id, Name: a.Name, ModelProvider: a.Provider, ModelID: a.ModelID,
		ThinkingLevel: a.ThinkingLevel, FallbackProvider: a.FallbackProvider, FallbackModelID: a.FallbackModelID,
		Instructions: a.Instructions, Avatar: a.Avatar, MainInstructions: a.MainInstructions, WorkInstructions: a.WorkInstructions, RunnerID: a.Workdir.RunnerID, Cwd: a.Workdir.Path, CreatedAt: time.Now().UnixMilli(),
	})
	if err == nil {
		s.Changes.Publish(change.TopicBots, change.TopicBoard)
	}
	return botView(row), err
}

// withDefaults fills the fields that p omits from the built-in default bot, so a new bot starts
// with its model, thinking level, fallback model, and workdir. A saved model that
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
	if p.Workdir == nil {
		workdir := d.Workdir
		p.Workdir = &workdir
	}
	return p, nil
}

// cleanBot validates a bot. old is the saved row, or nil for a new bot, whose workdir is copied
// from the default bot and is not resolved on its Runner.
func (s *Service) cleanBot(ctx context.Context, botID string, old *sqlc.Bot, a Bot, owner bool) (Bot, error) {
	a.Name = strings.TrimSpace(a.Name)
	if n := utf8.RuneCountInString(a.Name); n < 1 || n > 40 {
		return a, fmt.Errorf("%w: name must have 1 to 40 characters", ErrInvalid)
	}
	if a.ThinkingLevel != "" && !slices.Contains(thinkingLevels, a.ThinkingLevel) {
		return a, fmt.Errorf("%w: unknown thinking level %q", ErrInvalid, a.ThinkingLevel)
	}
	if old != nil {
		workdir, err := s.cleanWorkdir(ctx, botID, *old, a.Workdir, owner)
		if err != nil {
			return a, err
		}
		a.Workdir = workdir
	} else if !owner && runner.ReservedDockerRunnerID(a.Workdir.RunnerID) {
		return a, fmt.Errorf("%w: %w", ErrInvalid, runner.ErrRunnerDenied)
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

// cleanWorkdir validates a changed workdir. A workdir equal to the saved one is kept as stored,
// without resolving its Runner or opening it. A changed Runner must be registered; a changed path
// must exist on that Runner.
func (s *Service) cleanWorkdir(ctx context.Context, botID string, old sqlc.Bot, w Workdir, owner bool) (Workdir, error) {
	inputRunner := normalizeWorkdirRunner(w.RunnerID)
	path := strings.TrimSpace(w.Path)
	if inputRunner == old.RunnerID && path == old.Cwd {
		access, err := s.q.RunnerAccess(ctx, sqlc.RunnerAccessParams{BotID: botID, TargetID: old.RunnerID})
		if err != nil {
			return Workdir{}, err
		}
		if access.TaskTemporary {
			return Workdir{}, fmt.Errorf("%w: %w", ErrInvalid, runner.ErrRunnerDenied)
		}
		return Workdir{RunnerID: old.RunnerID, Path: old.Cwd}, nil
	}
	resolved, err := runner.ResolveRunner(ctx, s.q, inputRunner)
	if err != nil {
		if errors.Is(err, runner.ErrNotFound) || errors.Is(err, runner.ErrAmbiguous) {
			return Workdir{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		return Workdir{}, err
	}
	runnerID := ""
	switch {
	case resolved.ID == "" || resolved.Kind == runner.KindLocal:
	case !runner.IsRegisteredKind(resolved.Kind):
		return Workdir{}, fmt.Errorf("%w: %s has unsupported Runner kind %s", ErrInvalid, resolved.Name, resolved.Kind)
	default:
		runnerID = resolved.ID
	}
	access, err := s.q.RunnerAccess(ctx, sqlc.RunnerAccessParams{BotID: botID, TargetID: runnerID})
	if err != nil {
		return Workdir{}, err
	}
	if access.ManagementHost || access.TaskTemporary || !owner && (runner.ReservedDockerRunnerID(old.RunnerID) || access.ManagedTarget) {
		return Workdir{}, fmt.Errorf("%w: %w", ErrInvalid, runner.ErrRunnerDenied)
	}
	if path == "" {
		return Workdir{RunnerID: runnerID}, nil
	}
	if s.ResolvePath != nil {
		// The engine reads an empty Runner as the saved Runner of the bot, so Local is explicit.
		explicit := cmp.Or(runnerID, runner.LocalID)
		if owner && (access.ManagedTarget || runner.ReservedDockerRunnerID(access.SavedRunnerID)) {
			ctx = runner.OwnerWorkdir(ctx, botID, explicit)
		}
		resolvedPath, err := s.ResolvePath(ctx, botID, explicit, path)
		if err != nil {
			if errors.Is(err, runner.ErrInvalidPath) || errors.Is(err, runner.ErrUnavailable) {
				return Workdir{}, fmt.Errorf("%w: %w", ErrInvalid, err)
			}
			return Workdir{}, err
		}
		path = resolvedPath
	}
	return Workdir{RunnerID: runnerID, Path: path}, nil
}

// normalizeWorkdirRunner trims a workdir Runner reference, where "local" names the empty Runner.
func normalizeWorkdirRunner(ref string) string {
	ref = strings.TrimSpace(ref)
	if strings.EqualFold(ref, runner.LocalID) {
		return ""
	}
	return ref
}

// Home returns the storage root for a bot in the resolved data directory.
func Home(dataDir, id string) string {
	return filepath.Join(dataDir, "agents", id)
}
