package acpproc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

const SaveGrace = 250 * time.Millisecond

type Spec struct {
	Program string
	Args    []string
	Cwd     string
	Env     []string
	// The local catalog probe has always run in a separate session.
	NewSession bool
}

type Process struct {
	Pgid   int
	Stdin  io.WriteCloser
	Stdout io.Reader
	stop   func(bool) bool
	cmd    *exec.Cmd
}

func Start(ctx context.Context, spec Spec) (*Process, error) {
	input, stdin, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("cannot open ACP input: %w", err)
	}
	defer input.Close()
	stdout, output, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("cannot open ACP output: %w", err)
	}
	defer output.Close()
	cmd := exec.CommandContext(ctx, spec.Program, spec.Args...) //nolint:gosec // The owner selects the host executable. No shell is used.
	cmd.Cancel = nil                                            // Only the group cleanup can stop this process.
	cmd.Dir, cmd.Env = spec.Cwd, spec.Env
	cmd.Stdin, cmd.Stdout = input, output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: !spec.NewSession, Setsid: spec.NewSession}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	group := cmd.Process.Pid
	interrupt := sync.OnceFunc(func() {
		// Do not reap the leader before this signal. The kernel could reuse its PID.
		_ = syscall.Kill(-group, syscall.SIGKILL)
		_ = stdin.Close()
		_ = stdout.Close()
	})
	unwatch := context.AfterFunc(ctx, interrupt)
	return &Process{Pgid: group, Stdin: stdin, Stdout: stdout, cmd: cmd, stop: func(graceful bool) bool {
		defer unwatch()
		if graceful && ctx.Err() == nil {
			_ = stdin.Close()
			grace := time.NewTimer(SaveGrace)
			defer grace.Stop()
			select {
			case <-ctx.Done():
			case <-grace.C:
			}
		}
		interrupt()
		_ = cmd.Wait()
		return WaitGroupExit(group)
	}}, nil
}

// Stop ends the group and reaps its leader. Call Stop once. To save on EOF,
// keep reading Stdout during a graceful stop.
func (p *Process) Stop(graceful bool) bool { return p.stop(graceful) }

// ExitCode reports the exit code after Stop. A signal gives code -1.
func (p *Process) ExitCode() int { return p.cmd.ProcessState.ExitCode() }

// WaitGroupExit lets the new parent reap children without signaling the group again.
func WaitGroupExit(group int) bool {
	if !GroupExists(group) {
		return true
	}
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-deadline.C:
			return !GroupExists(group)
		case <-poll.C:
			if !GroupExists(group) {
				return true
			}
		}
	}
}

func GroupExists(group int) bool {
	// A saved group can belong to another process after a restart. Only test for it.
	return !errors.Is(syscall.Kill(-group, 0), syscall.ESRCH)
}
