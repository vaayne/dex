//go:build !linux

package acpproc

import (
	"context"
	"time"
)

const gracefulStopWait = 250 * time.Millisecond

func waitGracefulExit(ctx context.Context, _ int, _ func()) {
	grace := time.NewTimer(gracefulStopWait)
	defer grace.Stop()
	select {
	case <-ctx.Done():
	case <-grace.C:
	}
}
