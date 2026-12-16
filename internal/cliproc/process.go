package cliproc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
	NewSession bool
	bundledOAR bool
}

type Process struct {
	Pgid   int
	Stdout io.Reader
	stop   func(bool) bool
	cmd    *exec.Cmd
	stderr *stderrTail
}

func Start(ctx context.Context, spec Spec) (*Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stdout, output, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("cannot open CLI output: %w", err)
	}
	defer output.Close()
	cleanup := func() {}
	if spec.bundledOAR {
		path, err := unpackOAR()
		if err != nil {
			_ = stdout.Close()
			return nil, err
		}
		spec.Args = append([]string{path}, spec.Args...)
		cleanup = func() { _ = os.RemoveAll(filepath.Dir(path)) }
	}
	// The watcher owns cancellation. WaitDelay only bounds inherited stderr after exit.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), spec.Program, spec.Args...) //nolint:gosec // The owner selects the host executable. No shell is used.
	stderr := new(stderrTail)
	cmd.Dir, cmd.Env = spec.Cwd, spec.Env
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = output, stderr, time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: !spec.NewSession, Setsid: spec.NewSession}
	if err := cmd.Start(); err != nil {
		cleanup()
		_ = stdout.Close()
		return nil, err
	}
	p := &Process{Pgid: cmd.Process.Pid, Stdout: stdout, cmd: cmd, stderr: stderr}
	p.watchTerm(ctx, stdout, cleanup)
	return p, nil
}

// Stop reaps the leader and checks the group. After stdout EOF, allow a short
// interval for the CLI to exit with its own status before sending SIGTERM.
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
func (p *Process) watchTerm(ctx context.Context, stdout *os.File, cleanup func()) {
	done := make(chan struct{})
	go func() {
		_ = p.cmd.Wait()
		cleanup()
		close(done)
	}()
	stop := sync.OnceValue(func() bool {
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
	p.stop = func(graceful bool) bool {
		defer unwatch()
		if graceful {
			select {
			case <-done:
			case <-ctx.Done():
			case <-time.After(250 * time.Millisecond):
			}
		}
		return stop()
	}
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
	return strings.ToValidUTF8(string(*p.stderr), "?")
}
