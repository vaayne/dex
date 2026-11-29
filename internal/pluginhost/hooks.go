package pluginhost

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/task"
)

const (
	callHook = `await globalThis.dexPlugin.hooks["task.changed"](load("request")); return null;`
	// A Hook has no network access, so it gets the webhook limit.
	hookTimeout = webhookTimeout
	// maxHookFailures is the number of failed calls after which the Hook skips a Task change.
	maxHookFailures = 10
	// HookRetry is the delay after the first failed call. Each later failure adds the same delay.
	HookRetry = time.Second
	// hookCheck reads the cursors again when no commit woke the worker, for example after a
	// change that a migration wrote.
	hookCheck = time.Minute
	// hookBudgetWait is the delay when all VM slots are in use. A full budget is not a failure.
	hookBudgetWait = time.Second
)

// hookRequest is the input of a task.changed Hook. task is the current Task when Dex calls the Hook.
// The Hook gets no Source config, no secrets, and no network access.
type hookRequest struct {
	Type    string           `json:"type"`
	EntryID int64            `json:"entryId"`
	Config  api.PluginConfig `json:"config"`
	Task    hookTask         `json:"task"`
	Entry   hookEntry        `json:"entry"`
}

type hookTask struct {
	ID            string `json:"id"`
	Key           string `json:"key"`
	Title         string `json:"title"`
	Status        string `json:"status"`
	AssigneeBotID string `json:"assigneeBotId"`
}

type hookEntry struct {
	Seq        int64  `json:"seq"`
	Kind       string `json:"kind"`
	Tag        string `json:"tag"`
	ActorKind  string `json:"actorKind"`
	ActorBotID string `json:"actorBotId"`
	Trust      string `json:"trust"`
	Content    string `json:"content"`
	CreatedAt  int64  `json:"createdAt"`
}

// hookDelay is the retry time after a failed call. It applies only while the plugin generation and
// the failure count stay the same, so an Owner change retries at once. A restart retries at once.
type hookDelay struct {
	generation, failures int64
	until                time.Time
}

// wakeHooks asks the worker to read the cursors again after an Owner change.
func (s *Service) wakeHooks() {
	select {
	case s.hookWake <- struct{}{}:
	default:
	}
}

// RunHooks runs the task.changed worker until ctx ends. changes wakes it after a Task commit. Run
// only one worker, and stop it before Close.
func (s *Service) RunHooks(ctx context.Context, changes <-chan struct{}) {
	if !s.available() {
		return
	}
	for {
		timer := time.NewTimer(s.hookPass(ctx))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-changes:
		case <-s.hookWake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// hookPass calls the Hooks until no plugin can make progress. Each round gives each plugin at most
// one Task change, so a slow or failing Hook does not hold the other plugins. It returns the time
// until the next retry. Only one goroutine runs a pass.
func (s *Service) hookPass(ctx context.Context) time.Duration {
	wait := hookCheck
	if !s.available() {
		return wait
	}
	for ctx.Err() == nil {
		plugins, err := s.q.ListHookPlugins(ctx)
		if err != nil {
			if ctx.Err() == nil {
				slog.Error("list plugin Hooks", "error", err)
			}
			return wait
		}
		progress := false
		for _, p := range plugins {
			if ctx.Err() != nil {
				return wait
			}
			if d, ok := s.hookDelays[p.Name]; ok && d.generation == p.Generation && d.failures == p.HookFailures {
				if left := d.until.Sub(s.now()); left > 0 {
					wait = min(wait, left)
					continue
				}
			}
			entry, err := s.q.NextHookEntry(ctx, p.HookCursor.Int64)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err == nil {
				err = s.deliverHook(ctx, p, entry)
			}
			switch {
			case isBudgetError(err):
				return min(wait, hookBudgetWait)
			case err != nil:
				if ctx.Err() == nil {
					slog.Error("plugin Hook", "plugin", p.Name, "error", err)
				}
			default:
				progress = true
			}
		}
		if !progress {
			return wait
		}
	}
	return wait
}

// deliverHook calls the Hook once and saves the result. A plugin failure is a result, not an
// error. The error is for a full budget, a stop, or a database failure. The call holds no
// transaction, so a Task write never waits for a Hook.
func (s *Service) deliverHook(ctx context.Context, p sqlc.ListHookPluginsRow, row sqlc.NextHookEntryRow) error {
	archive, err := s.q.GetPluginPackage(ctx, sqlc.GetPluginPackageParams{Name: p.Name, Digest: p.Digest})
	if errors.Is(err, sql.ErrNoRows) {
		// The package changed after the list. The next round reads the new package.
		return nil
	}
	if err != nil {
		return err
	}
	_, script, err := packageFiles(archive)
	if err != nil {
		return err
	}
	config, err := decodeConfig(p.Config)
	if err != nil {
		return err
	}
	e := row.TaskEntry
	data, err := json.Marshal(hookRequest{
		Type: string(api.TaskChanged), EntryID: e.ID, Config: config,
		Task: hookTask{ID: e.TaskID, Key: task.FormatKey(row.TaskNumber), Title: row.TaskTitle, Status: row.TaskStatus, AssigneeBotID: row.TaskAssigneeBotID},
		Entry: hookEntry{
			Seq: e.Seq, Kind: e.Kind, Tag: e.Tag, ActorKind: e.ActorKind, ActorBotID: e.ActorBotID, Trust: e.Trust,
			Content: e.Content, CreatedAt: e.CreatedAt,
		},
	})
	if err != nil {
		return err
	}
	_, err = s.execute(callContext(ctx, p.Name, nil, nil), script, callHook, data, hookTimeout)
	if ctx.Err() != nil || errors.Is(err, errAborted) {
		// Dex stops. The cursor stays, so the Hook gets the change again after the start.
		return cmp.Or(ctx.Err(), err)
	}
	if isBudgetError(err) {
		return err
	}
	next := sqlc.FinishHookParams{Name: p.Name, Generation: p.Generation, PrevCursor: p.HookCursor, PrevFailures: p.HookFailures}
	switch failures := p.HookFailures + 1; {
	case err == nil:
		next.Cursor, next.Error = sql.NullInt64{Int64: e.ID, Valid: true}, p.HookError
		// Keep a skip diagnostic. Clear the error of a change that now went through.
		if p.HookFailures > 0 {
			next.Error = ""
		}
	case failures >= maxHookFailures:
		next.Cursor, next.Error = sql.NullInt64{Int64: e.ID, Valid: true}, fmt.Sprintf("Skipped Task change %d after %d failed attempts: %v", e.ID, maxHookFailures, err)
		slog.Warn("plugin Hook skipped a Task change", "plugin", p.Name, "entry", e.ID, "error", err)
	default:
		next.Cursor, next.Failures, next.Error = p.HookCursor, failures, fmt.Sprintf("Task change %d: %v", e.ID, err)
		s.hookDelays[p.Name] = hookDelay{generation: p.Generation, failures: failures, until: s.now().Add(s.hookRetry * time.Duration(failures))}
	}
	// A row that changed during the call keeps its state. The next round calls the Hook again.
	_, err = s.q.FinishHook(ctx, next)
	return err
}
