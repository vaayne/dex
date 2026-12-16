//go:build linux

package acpproc

import (
	"context"
	"errors"
	"time"

	"golang.org/x/sys/unix"
)

const gracefulStopWait = 3 * time.Second

func waitGracefulExit(ctx context.Context, pid int, kill func()) {
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		var siginfo unix.Siginfo
		for {
			err := unix.Waitid(unix.P_PID, pid, &siginfo, unix.WEXITED|unix.WNOWAIT, nil)
			if !errors.Is(err, unix.EINTR) {
				return
			}
		}
	}()

	grace := time.NewTimer(gracefulStopWait)
	defer grace.Stop()
	select {
	case <-exited:
		return
	case <-ctx.Done():
	case <-grace.C:
	}

	// Kill before waiting for waitid so the goroutine exits before cmd.Wait reaps the leader.
	kill()
	<-exited
}
