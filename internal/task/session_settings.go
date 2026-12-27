package task

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
)

type SessionSettings struct {
	Provider      string `json:"provider,omitempty"`
	ModelID       string `json:"modelId,omitempty"`
	ThinkingLevel string `json:"thinkingLevel,omitempty"`
	RunnerID      string `json:"runnerId,omitempty"`
	Cwd           string `json:"cwd,omitempty"`
}

func (s *SessionSettings) Overlay(next SessionSettings) {
	provider, model := cmp.Or(next.Provider, s.Provider), cmp.Or(next.ModelID, s.ModelID)
	if provider != s.Provider || model != s.ModelID {
		s.ThinkingLevel = ""
	}
	s.Provider, s.ModelID = provider, model
	s.ThinkingLevel = cmp.Or(next.ThinkingLevel, s.ThinkingLevel)
	s.RunnerID = cmp.Or(next.RunnerID, s.RunnerID)
	s.Cwd = cmp.Or(next.Cwd, s.Cwd)
}

type ModelCheck uint8

const (
	RunnerOnly ModelCheck = iota
	TaskModel
	SessionModel
)

// SessionCheck binds the directory probe to the selection read under the writer.
type SessionCheck struct {
	bot      string
	settings SessionSettings
	revision int64
	model    ModelCheck
	path     string
}

var errProbe = errors.New("check delivery Session outside the writer")

// WithSessionCheck releases the SQLite writer before contacting a Runner.
// The second transaction repeats the caller and replay checks before it commits.
func (s *Service) WithSessionCheck(ctx context.Context, write func(*SessionCheck) error) error {
	if s == nil || s.ValidateSession == nil {
		return write(nil)
	}
	check := &SessionCheck{}
	err := write(check)
	if !errors.Is(err, errProbe) {
		return err
	}

	check.path, err = s.ValidateSession(ctx, check.bot, check.settings, check.model)
	if err != nil {
		return fmt.Errorf("%w: delivery Session: %w", ErrInvalid, err)
	}
	return write(check)
}

func (l *Ledger) checked(ctx context.Context, botID string, settings SessionSettings, model ModelCheck) (SessionSettings, error) {
	bot, err := l.q.GetBot(ctx, botID)
	if err != nil {
		return settings, err
	}
	// Session storage needs both fields when either field overrides the Bot.
	if settings.Provider != "" || settings.ModelID != "" {
		settings.Provider = cmp.Or(settings.Provider, bot.ModelProvider)
		settings.ModelID = cmp.Or(settings.ModelID, bot.ModelID)
	}
	effective := settings
	if effective.ModelID == "" && effective.Provider == "" {
		// A location-only override keeps the Bot's model and effort contract.
		if model == TaskModel && settings.ThinkingLevel == "" {
			model = SessionModel
		}
		effective.ModelID, effective.Provider = bot.ModelID, bot.ModelProvider
		effective.ThinkingLevel = cmp.Or(settings.ThinkingLevel, bot.ThinkingLevel)
	}
	if effective.RunnerID == "" {
		effective.RunnerID = cmp.Or(bot.RunnerID, runner.LocalID)
		effective.Cwd = cmp.Or(settings.Cwd, bot.Cwd)
	}
	var revision int64
	if effective.RunnerID != runner.LocalID {
		env, err := l.q.GetRunner(ctx, effective.RunnerID)
		if errors.Is(err, sql.ErrNoRows) {
			return settings, fmt.Errorf("%w: Runner %q is unavailable", ErrInvalid, effective.RunnerID)
		}
		if err != nil {
			return settings, err
		}
		revision = env.UpdatedAt
	}
	if l.Check == nil {
		return settings, ErrForbidden
	}
	if l.Check.bot == "" {
		*l.Check = SessionCheck{bot: botID, settings: effective, revision: revision, model: model}
		return settings, errProbe
	}
	if l.Check.bot != botID || l.Check.settings != effective || l.Check.revision != revision || l.Check.model != model {
		return settings, ErrConflict
	}
	if settings.Cwd != "" {
		settings.Cwd = l.Check.path
	}
	return settings, nil
}

func (l *Ledger) saveSettings(ctx context.Context, t sqlc.Task, source string, s SessionSettings) error {
	if s == (SessionSettings{}) {
		return nil
	}
	if s.Cwd != "" && strings.TrimSpace(s.Cwd) == "" {
		return fmt.Errorf("%w: empty working directory", ErrInvalid)
	}
	if s.RunnerID != "" {
		resolved, err := runner.ResolveRunner(ctx, l.q, s.RunnerID)
		if err != nil && !errors.Is(err, runner.ErrNotFound) && !errors.Is(err, runner.ErrAmbiguous) {
			return err
		}
		if err != nil || resolved.ID == "" {
			return fmt.Errorf("%w: invalid Runner %q", ErrInvalid, s.RunnerID)
		}
		s.RunnerID = resolved.ID
	}
	if t.Status == StatusReady {
		selected, err := l.selection(ctx, t, source, s)
		if err != nil {
			return err
		}
		checked, err := l.checked(ctx, t.AssigneeBotID, selected, TaskModel)
		if err != nil {
			return err
		}
		if s.Cwd != "" {
			s.Cwd = checked.Cwd
		}
	}
	return l.q.SaveTaskSessionSettings(ctx, sqlc.SaveTaskSessionSettingsParams{TaskID: t.ID, Provider: s.Provider, ModelID: s.ModelID, ThinkingLevel: s.ThinkingLevel, RunnerID: s.RunnerID, Cwd: s.Cwd})
}

func (l *Ledger) selection(ctx context.Context, t sqlc.Task, source string, s SessionSettings) (SessionSettings, error) {
	if t.Generation != 1 || s.RunnerID != "" {
		return s, nil
	}
	if source == "" {
		var err error
		source, err = l.q.TaskCreationSource(ctx, t.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return s, err
		}
	}
	if source != "" {
		prior, err := l.q.TaskGrantSelection(ctx, sqlc.TaskGrantSelectionParams{SourceID: source, BotID: t.AssigneeBotID})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return s, err
		}
		s.RunnerID = prior.RunnerID
		s.Cwd = cmp.Or(s.Cwd, prior.Cwd)
	}
	return s, nil
}

func (l *Ledger) configureDelivery(ctx context.Context, t sqlc.Task, conv sqlc.Session, source string, created bool) error {
	row, err := l.q.GetTaskSessionSettings(ctx, t.ID)
	configured := err == nil
	if !configured && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	modelCheck := RunnerOnly
	if configured {
		modelCheck = TaskModel
	}
	if !created {
		if configured {
			modelCheck = SessionModel
			delivered, err := l.q.HasDeliveredTask(ctx, sqlc.HasDeliveredTaskParams{TaskID: t.ID, SessionID: conv.ID})
			if err != nil {
				return err
			}
			if !delivered {
				return fmt.Errorf("%w: the linked Session has never delivered this Task. Cannot apply its settings to an existing conversation", ErrInvalid)
			}
		}
		if configured || l.Check != nil && (conv.ModelID != "" || conv.ThinkingLevel != "" || conv.RunnerID != "" || conv.Cwd != "") {
			_, err = l.checked(ctx, conv.BotID, SessionSettings{conv.ModelProvider, conv.ModelID, conv.ThinkingLevel, conv.RunnerID, conv.Cwd}, modelCheck)
			return err
		}
		return nil
	}
	s, err := l.selection(ctx, t, source, SessionSettings{row.Provider, row.ModelID, row.ThinkingLevel, row.RunnerID, row.Cwd})
	if err != nil || s == (SessionSettings{}) {
		return err
	}
	if configured || l.Check != nil {
		s, err = l.checked(ctx, conv.BotID, s, modelCheck)
		if err != nil {
			return err
		}
	}
	n, err := l.q.SetSessionRunner(ctx, sqlc.SetSessionRunnerParams{ID: conv.ID, BotID: conv.BotID, RunnerID: s.RunnerID})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	if err = l.q.SetSessionCwd(ctx, sqlc.SetSessionCwdParams{ID: conv.ID, BotID: conv.BotID, Cwd: s.Cwd}); err != nil {
		return err
	}
	return l.q.SetSessionSettings(ctx, sqlc.SetSessionSettingsParams{ID: conv.ID, BotID: conv.BotID, ModelProvider: s.Provider, ModelID: s.ModelID, ThinkingLevel: s.ThinkingLevel})
}
