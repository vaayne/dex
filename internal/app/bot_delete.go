package app

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"time"

	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/channel/pairing"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/session"
)

func pendingBotDeletion(row sqlc.BotDeletion) (db.DeletedBot, error) {
	d := db.DeletedBot{BotID: row.BotID, RunnerID: row.RunnerID, RunnerSandboxID: row.RunnerSandboxID}
	err := json.Unmarshal([]byte(row.LegacyVaultFiles), &d.LegacyVaultFiles)
	return d, err
}

func reconcileBotDeletion(ctx context.Context, dataDir string, q *sqlc.Queries, envs *runner.Manager, pairing *pairing.Service, d db.DeletedBot) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	id := d.BotID
	pairing.StopChannels(id)
	steps := []struct {
		name string
		run  func() error
	}{
		{"release sandbox", func() error { return envs.ReleaseDeletedBot(ctx, id, d.RunnerID, d.RunnerSandboxID) }},
		{"remove Bot home", func() error { return bot.RemoveBotHome(dataDir, id) }},
		{"remove Bot memory", func() error { return engine.RemoveBotMemory(ctx, dataDir, id) }},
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

func reconcilePendingBotDeletions(ctx context.Context, q *sqlc.Queries, sessions *session.Service) {
	rows, err := q.ListBotDeletions(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "list Bot deletions", "err", err)
		}
		return
	}
	for _, row := range rows {
		deleted, err := pendingBotDeletion(row)
		if err != nil {
			slog.WarnContext(ctx, "invalid Bot deletion receipt", "bot", row.BotID)
			continue
		}
		sessions.ReconcileBotDeletion(ctx, deleted)
	}
}
