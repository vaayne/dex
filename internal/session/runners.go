package session

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
)

var (
	// ErrRunnerInvalid is a session environment that does not exist or that a session cannot
	// select.
	ErrRunnerInvalid = errors.New("invalid session Runner")
)

// SessionRunner returns the explicit execution environment of the session ref, or empty when
// it follows its bot. The engine calls it for each tool call. A native conversation without a
// stored session follows its bot: session stores the execution ID before the first input, so no
// tool of a session runs before its row exists.
func (s *Service) SessionRunner(ctx context.Context, ref engine.Ref) (string, error) {
	conv, err := s.q.GetSessionByExecution(ctx, sqlc.GetSessionByExecutionParams{BotID: ref.BotID, ExecutionID: sql.NullInt64{Int64: ref.ID, Valid: true}})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return conv.RunnerID, nil
}

// checkRunner validates an explicit selection without opening the environment.
func checkRunner(ctx context.Context, q *sqlc.Queries, runnerID string) error {
	if runnerID == runner.LocalID {
		return nil
	}
	row, err := q.GetRunner(ctx, runnerID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s does not exist; call runner_list", ErrRunnerInvalid, runnerID)
	}
	if err != nil {
		return err
	}
	if !runner.IsRegisteredKind(runner.Kind(row.Kind)) {
		return fmt.Errorf("%w: %s has unsupported Runner kind %s", ErrRunnerInvalid, row.Name, row.Kind)
	}
	return nil
}

// effectiveRunner is the environment that a session with selection id runs in: id, or the
// environment of the bot for an empty id.
func effectiveRunner(bot sqlc.Bot, id string) string {
	if id != "" {
		return id
	}
	if bot.RunnerID == "" {
		return runner.LocalID
	}
	return bot.RunnerID
}

// SetRunner selects the execution environment of a Session. An empty value follows its Bot.
func (s *Service) SetRunner(ctx context.Context, botID string, id int64, runnerID string) (Session, error) {
	if err := s.saveSessionSelection(ctx, botID, id, nil, &runnerID); err != nil {
		return Session{}, err
	}
	return s.Get(ctx, botID, id)
}

type sessionSelection struct {
	conv     sqlc.Session
	settings Settings
	selected string
	from, to string
}

func readSessionSelection(ctx context.Context, q *sqlc.Queries, botID string, id int64, update func(Settings) Settings, runnerID *string) (sessionSelection, error) {
	conv, err := q.GetSession(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && conv.BotID != botID) {
		return sessionSelection{}, ErrNotFound
	}
	if err != nil {
		return sessionSelection{}, err
	}
	if !acceptsInput(conv.ChannelKey, conv.ParentID) {
		if runnerID != nil {
			return sessionSelection{}, ErrProjectForbidden
		}
		if !strings.HasPrefix(conv.ChannelKey, "automation:") {
			return sessionSelection{}, ErrSettingsForbidden
		}
	}
	bot, err := q.GetBot(ctx, botID)
	if err != nil {
		return sessionSelection{}, err
	}
	settings := Settings{Provider: conv.ModelProvider, ModelID: conv.ModelID, ThinkingLevel: conv.ThinkingLevel, AcpMode: conv.AcpMode}
	selected := conv.RunnerID
	if runnerID != nil {
		selected = *runnerID
		if selected != "" {
			if err := checkRunner(ctx, q, selected); err != nil {
				return sessionSelection{}, err
			}
		}
		provider, err := explicitAcpProvider(ctx, q, cmp.Or(settings.Provider, bot.ModelProvider), cmp.Or(settings.ModelID, bot.ModelID))
		if err != nil {
			return sessionSelection{}, err
		}
		if provider.Api == "acp" {
			if err := checkAcpRunner(ctx, q, provider, effectiveRunner(bot, selected)); err != nil {
				return sessionSelection{}, err
			}
			if settings.ModelID != "" {
				selected = cmp.Or(provider.RunnerID, runner.LocalID)
			}
		}
	} else {
		settings = update(settings)
		provider, err := explicitAcpProvider(ctx, q, settings.Provider, settings.ModelID)
		if err != nil {
			return sessionSelection{}, err
		}
		if provider.Api == "acp" {
			selected = cmp.Or(provider.RunnerID, runner.LocalID)
		} else if settings.ModelID == "" && conv.ModelID != "" {
			provider, err := explicitAcpProvider(ctx, q, bot.ModelProvider, bot.ModelID)
			if err != nil {
				return sessionSelection{}, err
			}
			if provider.Api == "acp" {
				selected = ""
			}
		}
	}
	from, to := effectiveRunner(bot, conv.RunnerID), effectiveRunner(bot, selected)
	// A reusable Automation binds this Session to its own Runner before each run.
	if id, ok := strings.CutPrefix(conv.ChannelKey, "automation:"); from != to && ok && !strings.Contains(id, ":") {
		a, err := q.GetAutomation(ctx, sqlc.GetAutomationParams{ID: id, BotID: botID})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return sessionSelection{}, err
		}
		if err == nil && a.Session == "reuse" && to != effectiveRunner(bot, a.RunnerID) {
			return sessionSelection{}, fmt.Errorf("%w: change the Automation's Runner first", engine.ErrBusy)
		}
	}
	return sessionSelection{conv: conv, settings: settings, selected: selected, from: from, to: to}, nil
}

func (s *Service) saveSessionSelection(ctx context.Context, botID string, id int64, update func(Settings) Settings, runnerID *string) error {
	unlock, err := s.lockSession(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	selection, err := readSessionSelection(ctx, s.q, botID, id, update, runnerID)
	if err != nil {
		return err
	}
	if update != nil && s.checkSettings != nil {
		if err := s.checkSettings(ctx, selection.settings); err != nil {
			return err
		}
	}
	changed := selection.from != selection.to
	if changed {
		fence := s.botFence(botID)
		if !fence.TryLock() {
			return fmt.Errorf("%w: Dex is using the Runner; try the change again", engine.ErrBusy)
		}
		defer fence.Unlock()
		if s.leaseUntil.Load() != 0 {
			return engine.ErrMaintenance
		}
		if err := checkSessionMoveWork(ctx, s.q, id); err != nil {
			return err
		}
		if ref := selection.conv.ExecutionID; ref.Valid {
			if err := s.engine.SessionRunnerChangeIdle(ctx, engine.Ref{BotID: botID, ID: ref.Int64}); err != nil {
				return err
			}
		}
		// Order the commit against the maintenance check, without holding the writer during native reads.
		s.admissionMu.RLock()
		defer s.admissionMu.RUnlock()
		if s.leaseUntil.Load() != 0 {
			return engine.ErrMaintenance
		}
	} else {
		release, err := s.enterNative(botID)
		if err != nil {
			return fmt.Errorf("%w: %w", engine.ErrBusy, err)
		}
		defer release()
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	current, err := readSessionSelection(ctx, q, botID, id, update, runnerID)
	if err != nil {
		return err
	}
	if current.from != selection.from || current.to != selection.to || current.selected != selection.selected ||
		current.settings != selection.settings || current.conv.ExecutionID != selection.conv.ExecutionID {
		return fmt.Errorf("%w: the Session settings or Runner changed; try again", engine.ErrBusy)
	}
	if changed {
		// Inputs can enter the receipt queue while the fence blocks native admission.
		if err := checkSessionMoveWork(ctx, q, id); err != nil {
			return err
		}
		if _, err := q.CancelMonitorsBySession(ctx, sqlc.CancelMonitorsBySessionParams{
			SessionID: id, UpdatedAt: s.now().UnixMilli(), Outcome: "Session Runner changed",
		}); err != nil {
			return err
		}
	}
	c := selection.settings
	if err := q.SetSessionSettings(ctx, sqlc.SetSessionSettingsParams{
		ModelProvider: c.Provider, ModelID: c.ModelID, ThinkingLevel: c.ThinkingLevel, AcpMode: c.AcpMode,
		RunnerID: selection.selected, RunnerChanged: boolInt(changed), ID: id, BotID: botID,
	}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.Changes.Publish(change.TopicSessions, change.TopicBoard, change.TopicAutomations)
	return nil
}

func checkSessionMoveWork(ctx context.Context, q *sqlc.Queries, id int64) error {
	block, err := q.SessionMoveBlocker(ctx, id)
	if err != nil {
		return err
	}
	switch block {
	case "unknown":
		return fmt.Errorf("%w: a Process might still run on the current Runner; check it there or fork the Session", engine.ErrBusy)
	case "busy":
		return fmt.Errorf("%w: wait for input, Processes, or Stops to end before you change the Runner", engine.ErrBusy)
	}
	return nil
}

func runnerName(ctx context.Context, q *sqlc.Queries, id string) (string, error) {
	if id == runner.LocalID {
		return id, nil
	}
	row, err := q.GetRunner(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return id, nil
	}
	return row.Name, err
}
