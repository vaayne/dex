package app

import (
	"context"
	"time"
)

// ConfigureBotDeletionTest coordinates real receipt and reconciliation paths in HTTP tests.
func ConfigureBotDeletionTest(cfg *Config, committed func(context.Context), retry time.Duration) {
	cfg.afterBotDeleteCommit = committed
	cfg.botDeletionRetry = retry
}
