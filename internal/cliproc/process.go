package cliproc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Spec struct {
	Program string
	Args    []string
	Cwd     string
	Env     []string
	// The local catalog probe has always run in a separate session.
	NewSession    bool
	GracefulTerm  bool
	CaptureStderr bool
}

type Process struct {
	Pgid   int
	Stdin  io.WriteCloser
	Stdout io.Reader
	stop   func(bool) bool
	cmd    *exec.Cmd
	stderr *stderrTail
}

func Start(ctx context.Context, spec Spec) (*Process, error) {
	input, stdin, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("cannot open CLI input: %w", err)
	}
	defer input.Close()
	stdout, output, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("cannot open CLI output: %w", err)
	}
	defer output.Close()
	startCtx := ctx
	if spec.CaptureStderr {
		if err := ctx.Err(); err != nil {
			_ = stdin.Close()
			_ = stdout.Close()
			return nil, err
		}
		// WaitDelay must only bound inherited stderr after exit. Our watcher owns cancellation.
		startCtx = context.WithoutCancel(ctx)
	}
	cmd := exec.CommandContext(startCtx, spec.Program, spec.Args...) //nolint:gosec // The owner selects the host executable. No shell is used.
	cmd.Cancel = nil                                                 // Only the group cleanup can stop this process.
	cmd.Dir, cmd.Env = spec.Cwd, spec.Env
	cmd.Stdin, cmd.Stdout = input, output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: !spec.NewSession, Setsid: spec.NewSession}
	var stderr *stderrTail
	if spec.CaptureStderr {
		stderr = new(stderrTail)
		cmd.Stderr = stderr
		cmd.WaitDelay = time.Second // A descendant can inherit the pipe.
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	group := cmd.Process.Pid
	p := &Process{Pgid: group, Stdin: stdin, Stdout: stdout, cmd: cmd, stderr: stderr}
	if spec.GracefulTerm {
		p.watchTerm(ctx, stdout)
		return p, nil
	}
	interrupt := sync.OnceFunc(func() {
		// Do not reap the leader before this signal. The kernel could reuse its PID.
		_ = syscall.Kill(-group, syscall.SIGKILL)
		_ = stdin.Close()
		_ = stdout.Close()
	})
	unwatch := context.AfterFunc(ctx, interrupt)
	p.stop = func(graceful bool) bool {
		defer unwatch()
		if graceful && ctx.Err() == nil {
			_ = stdin.Close()
			grace := time.NewTimer(250 * time.Millisecond)
			defer grace.Stop()
			select {
			case <-ctx.Done():
			case <-grace.C:
			}
		}
		interrupt()
		_ = cmd.Wait()
		return WaitGroupExit(group)
	}
	return p, nil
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

// Give the CLI time to dispose of runtimes in their own process groups.
func (p *Process) watchTerm(ctx context.Context, stdout *os.File) {
	done := make(chan struct{})
	go func() { _ = p.cmd.Wait(); close(done) }()
	stop := sync.OnceValue(func() bool {
		defer p.Stdin.Close()
		defer stdout.Close()
		select {
		case <-done:
		default:
			_ = p.cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				_ = syscall.Kill(-p.Pgid, syscall.SIGKILL)
				<-done
			}
		}
		return WaitGroupExit(p.Pgid)
	})
	unwatch := context.AfterFunc(ctx, func() { stop() })
	p.stop = func(bool) bool { unwatch(); return stop() }
}

// StderrLimit bounds the retained stderr tail in bytes.
const StderrLimit = 8 << 10

type stderrTail []byte

func (b *stderrTail) Write(data []byte) (int, error) {
	const size = StderrLimit
	n := len(data)
	if n >= size {
		*b = append((*b)[:0], data[n-size:]...)
	} else {
		if extra := len(*b) + n - size; extra > 0 {
			*b = (*b)[:copy(*b, (*b)[extra:])]
		}
		*b = append(*b, data...)
	}
	return n, nil
}

// Stderr returns the captured tail after Stop.
func (p *Process) Stderr() string {
	if p.stderr == nil {
		return ""
	}
	return strings.ToValidUTF8(string(*p.stderr), "?")
}
