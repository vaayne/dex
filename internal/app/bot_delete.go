package app

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"time"

	"github.com/recally-io/dex/internal/bot"
	"github.com/recally-io/dex/internal/channel/pairing"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
)

// startBotDeletion registers cleanup before Close waits. If shutdown has already
// begun, the caller still owns the reservation and the receipt is retried at startup.
func (a *App) startBotDeletion(cleanup func()) bool {
	a.deletionMu.Lock()
	defer a.deletionMu.Unlock()
	if a.deletionClosed {
		return false
	}
	a.wg.Go(cleanup)
	return true
}

func pendingBotDeletion(row sqlc.BotDeletion) (db.DeletedBot, error) {
	d := db.DeletedBot{BotID: row.BotID, RunnerID: row.RunnerID, RunnerSandboxID: row.RunnerSandboxID}
	err := json.Unmarshal([]byte(row.LegacyVaultFiles), &d.LegacyVaultFiles)
	return d, err
}

func reconcileBotDeletion(ctx context.Context, dataDir string, q *sqlc.Queries, native *engine.Bots, envs *runner.Manager, pairing *pairing.Service, cancelMCP func(string), d db.DeletedBot, lease *engine.DeleteLease) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	id := d.BotID
	pairing.StopChannels(id)
	if cancelMCP != nil {
		cancelMCP(id)
	}
	closeBot := func() error {
		if lease != nil {
			return lease.CommitClose(ctx)
		}
		return native.CloseDeletedBot(ctx, id)
	}
	steps := []struct {
		name string
		run  func() error
	}{
		{"close runtime", closeBot},
		{"release sandbox", func() error { return envs.ReleaseDeletedBot(ctx, id, d.RunnerID, d.RunnerSandboxID) }},
		{"remove Bot home", func() error { return bot.RemoveBotHome(dataDir, id) }},
		{"remove Bot memory", func() error { return native.RemoveBotMemory(ctx, id) }},
		{"remove legacy vault files", func() error { return bot.RemoveBotLegacyVaultFiles(dataDir, d.LegacyVaultFiles) }},
		{"finish cleanup receipt", func() error { return q.FinishBotDeletion(ctx, id) }},
	}
	for _, step := range steps {
		if err := step.run(); err != nil {
			// Do not record a URL, filesystem path, secret or provider response from an error.
			summary := fmt.Sprintf("cannot %s", step.name)
			slog.Warn("Bot deletion cleanup pending", "bot", id, "step", step.name)
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := q.SetBotDeletionError(saveCtx, sqlc.SetBotDeletionErrorParams{BotID: id, LastError: summary}); err != nil {
				slog.Warn("record Bot deletion cleanup error", "bot", id)
			}
			return
		}
	}
}
