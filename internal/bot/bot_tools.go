package bot

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/session"
)

// Patch changes the fields that are not nil.
type Patch struct {
	Name, Instructions, Avatar, MainInstructions, WorkInstructions, Provider, ModelID, ThinkingLevel, FallbackProvider, FallbackModelID *string
	Workdir                                                                                                                             *Workdir
}

func applyPatch(a *Bot, p Patch) {
	if p.Provider != nil && *p.Provider != a.Provider || p.ModelID != nil && *p.ModelID != a.ModelID {
		a.ThinkingLevel = ""
	}
	for _, f := range []struct {
		dst *string
		src *string
	}{
		{&a.Name, p.Name},
		{&a.Instructions, p.Instructions},
		{&a.Avatar, p.Avatar},
		{&a.MainInstructions, p.MainInstructions}, {&a.WorkInstructions, p.WorkInstructions},
		{&a.Provider, p.Provider},
		{&a.ModelID, p.ModelID},
		{&a.ThinkingLevel, p.ThinkingLevel},
		{&a.FallbackProvider, p.FallbackProvider},
		{&a.FallbackModelID, p.FallbackModelID},
	} {
		if f.src != nil {
			*f.dst = *f.src
		}
	}
	if p.Workdir != nil {
		a.Workdir = *p.Workdir
	}
}

// patchBot merges a patch into a saved active bot and applies the checks of SaveBot. The
// read and the write share one lock, so two patches cannot lose each other's fields.
func (s *Service) patchBot(ctx context.Context, caller, id string, p Patch) (Bot, error) {
	var (
		oldRow sqlc.Bot
		out    Bot
	)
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
		if err := runner.CheckRunnerAccess(ctx, s.q, caller, cmp.Or(oldRow.RunnerID, runner.LocalID)); err != nil {
			return err
		}
		a := botView(oldRow)
		applyPatch(&a, p)
		var cleanErr error
		a, cleanErr = s.cleanBot(ctx, id, &oldRow, a, false)
		if cleanErr != nil {
			return cleanErr
		}
		if err := s.saveSettings(ctx, oldRow, sqlc.UpdateBotSettingsParams{
			ContextWindow: oldRow.ContextWindow,
			ModelProvider: a.Provider, ModelID: a.ModelID, ThinkingLevel: a.ThinkingLevel,
			FallbackProvider: a.FallbackProvider, FallbackModelID: a.FallbackModelID,
			Instructions: a.Instructions, Avatar: a.Avatar, MainInstructions: a.MainInstructions, WorkInstructions: a.WorkInstructions, RunnerID: a.Workdir.RunnerID, Cwd: a.Workdir.Path, ID: id, Name: a.Name,
		}); err != nil {
			return err
		}
		out = a
		return nil
	}()
	if err != nil {
		return Bot{}, err
	}
	if oldRow.RunnerID != out.Workdir.RunnerID && s.OnRunnerChanged != nil {
		s.OnRunnerChanged(ctx, id, oldRow.RunnerID, oldRow.RunnerSandboxID)
	}
	return out, nil
}

// resolveBot finds an active bot by ID, then by name without regard to case. A name that two bots
// share is an error, so a tool never changes the wrong bot.
func (s *Service) resolveBot(ctx context.Context, ref string) (Bot, error) {
	ref = strings.TrimSpace(ref)
	bots, err := s.ListBots(ctx)
	if err != nil {
		return Bot{}, err
	}
	var named []Bot
	for _, a := range bots {
		if a.ID == ref {
			return a, nil
		}
		if strings.EqualFold(a.Name, ref) {
			named = append(named, a)
		}
	}
	switch len(named) {
	case 0:
		return Bot{}, fmt.Errorf("%w: no active bot has the ID or name %q", ErrNotFound, ref)
	case 1:
		return named[0], nil
	default:
		return Bot{}, fmt.Errorf("%w: %d bots are named %q; use the ID", ErrInvalid, len(named), ref)
	}
}

// Tools serves the bot tools. It owns the mapping from tool input to the same
// service calls that the web uses; session.Service checks the source of every call.
type Tools struct {
	Bots       *Service
	Sessions   *session.Service
	Extensions func(ctx context.Context, botID string) (engine.ExtensionInfo, error)
}

func botInfo(a Bot) Info {
	return Info{
		ID: a.ID, Name: a.Name, Provider: a.Provider, ModelID: a.ModelID, ThinkingLevel: a.ThinkingLevel,
		FallbackProvider: a.FallbackProvider, FallbackModelID: a.FallbackModelID,
		Instructions: a.Instructions, Avatar: a.Avatar, MainInstructions: a.MainInstructions, WorkInstructions: a.WorkInstructions, Workdir: a.Workdir,
	}
}

// Handlers returns the engine callbacks.
func (t *Tools) Handlers() Handlers {
	return Handlers{List: t.list, Get: t.get, Create: t.create, Update: t.update, Delete: t.askDelete}
}

func (t *Tools) list(ctx context.Context, c engine.TaskContext) ([]Info, error) {
	if err := t.Sessions.ToolBotCaller(ctx, c, false); err != nil {
		return nil, err
	}
	bots, err := t.Bots.ListBots(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := t.Bots.q.BotRunningSessions(ctx)
	if err != nil {
		return nil, err
	}
	running := make(map[string]int64, len(rows))
	for _, row := range rows {
		running[row.BotID] = row.Sessions
	}
	out := make([]Info, len(bots))
	for i, a := range bots {
		a.MainInstructions, a.WorkInstructions = "", ""
		out[i] = botInfo(a)
		out[i].Instructions, _, _ = strings.Cut(strings.TrimSpace(a.Instructions), "\n")
		// Not Activity.ActiveSessions: that sidebar count leaves Main out, and bot_delete refuses
		// a bot that has any pending input.
		n := running[a.ID]
		out[i].RunningSessions = &n
	}
	return out, nil
}

func (t *Tools) get(ctx context.Context, c engine.TaskContext, ref string) (Info, error) {
	if err := t.Sessions.ToolBotCaller(ctx, c, false); err != nil {
		return Info{}, err
	}
	a, err := t.Bots.resolveBot(ctx, ref)
	if err != nil {
		return Info{}, err
	}
	info, err := t.Extensions(ctx, a.ID)
	if err != nil {
		return Info{}, err
	}
	out := botInfo(a)
	for _, skill := range info.Skills {
		out.Skills = append(out.Skills, skill.Name)
	}
	for _, server := range info.Servers {
		out.McpServers = append(out.McpServers, server.Name)
	}
	return out, nil
}

func (t *Tools) create(ctx context.Context, c engine.TaskContext, p ToolPatch) (Info, error) {
	if err := t.Sessions.ToolBotCaller(ctx, c, true); err != nil {
		return Info{}, err
	}
	created, err := t.Bots.createBot(ctx, Patch{
		Name: p.Name, Avatar: p.Avatar, Instructions: p.Instructions, MainInstructions: p.MainInstructions, WorkInstructions: p.WorkInstructions, Provider: p.Provider, ModelID: p.ModelID,
		ThinkingLevel: p.ThinkingLevel, FallbackProvider: p.FallbackProvider, FallbackModelID: p.FallbackModelID,
	}, false)
	return botInfo(created), err
}

func (t *Tools) update(ctx context.Context, c engine.TaskContext, p ToolPatch) (Info, error) {
	if err := t.Sessions.ToolBotCaller(ctx, c, true); err != nil {
		return Info{}, err
	}
	target, err := t.Bots.resolveBot(ctx, p.Bot)
	if err != nil {
		return Info{}, err
	}
	updated, err := t.Bots.patchBot(ctx, c.BotID, target.ID, Patch{
		Name: p.Name, Avatar: p.Avatar, Instructions: p.Instructions, MainInstructions: p.MainInstructions, WorkInstructions: p.WorkInstructions, Provider: p.Provider, ModelID: p.ModelID,
		ThinkingLevel: p.ThinkingLevel, FallbackProvider: p.FallbackProvider, FallbackModelID: p.FallbackModelID,
		Workdir: p.Workdir,
	})
	return botInfo(updated), err
}

func (t *Tools) askDelete(ctx context.Context, c engine.TaskContext, a DeleteArgs) (session.QuestionInfo, error) {
	if err := t.Sessions.ToolBotCaller(ctx, c, true); err != nil {
		return session.QuestionInfo{}, err
	}
	target, err := t.Bots.resolveBot(ctx, a.Bot)
	if err != nil {
		return session.QuestionInfo{}, err
	}
	return t.Sessions.ToolAskDelete(ctx, c, target.ID, target.Name, a.Reason)
}
