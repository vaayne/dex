package oar

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// StderrLimit bounds the retained stderr tail in bytes.
const StderrLimit = 8 << 10

// CLIResult reports the final state of one OAR CLI process.
type CLIResult struct {
	GroupGone bool
	ExitCode  int
	Stderr    string
}

// CLISpec describes one resolved OAR CLI process invocation.
type CLISpec struct {
	Program string
	Args    []string
	CWD     string
	Env     []string
	// The local catalog probe has always run in a separate session.
	NewSession bool
}

// CLIProcess is one running OAR CLI invocation.
type CLIProcess struct {
	Stdout io.Reader
	PGID   int
	stop   func(bool) CLIResult
}

// Stop waits for the process and reports its final state. Stdout closes after completion.
func (p *CLIProcess) Stop(graceful bool) CLIResult {
	if p == nil || p.stop == nil {
		return CLIResult{}
	}
	return p.stop(graceful)
}

// StartCLI starts one OAR CLI invocation. Supported Codex runs use the Go OAR
// app-server adaptor when codex is available in the launch environment; all
// other invocations run the configured OAR executable.
func StartCLI(ctx context.Context, spec CLISpec) (*CLIProcess, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if run, codexPath, ok := goCodexRun(spec); ok {
		proc, err := startGoCodexCLI(ctx, spec, run, codexPath)
		if err == nil {
			return proc, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return startProgramCLI(ctx, spec)
}

func goCodexRun(spec CLISpec) (RunSpec, string, bool) {
	if filepath.Base(spec.Program) != "oar" || len(spec.Args) == 0 || spec.Args[0] != "run" {
		return RunSpec{}, "", false
	}
	run, err := ParseRunArgs(spec.Args)
	if err != nil || run.Runtime != "codex" {
		return RunSpec{}, "", false
	}
	codexPath, err := lookupExecutable("codex", spec.Env)
	if err != nil {
		return RunSpec{}, "", false
	}
	return run, codexPath, true
}

func startGoCodexCLI(ctx context.Context, spec CLISpec, runSpec RunSpec, codexPath string) (*CLIProcess, error) {
	reader, writer := io.Pipe()
	run, err := startCodexAppServer(ctx, runSpec, spec.CWD, spec.Env, writer, codexPath)
	if err != nil {
		_ = writer.Close()
		_ = reader.Close()
		return nil, err
	}
	go func() {
		<-run.finished
		result := run.Result()
		WriteCodexOutcome(writer, result.Err, result.Stderr)
		_ = writer.Close()
	}()
	pgid := run.PID()
	return &CLIProcess{Stdout: reader, PGID: pgid, stop: func(graceful bool) CLIResult {
		return stopGoCodexCLI(ctx, run, reader, graceful)
	}}, nil
}

func stopGoCodexCLI(ctx context.Context, run *CodexAppRun, reader *io.PipeReader, graceful bool) CLIResult {
	if !graceful || ctx.Err() != nil {
		_ = reader.Close()
		run.Kill()
	}
	wait := time.NewTimer(3 * time.Second)
	defer wait.Stop()
	var result CodexRunResult
	select {
	case <-run.finished:
		result = run.Result()
	case <-wait.C:
		_ = reader.Close()
		run.Kill()
		settle := time.NewTimer(2 * time.Second)
		defer settle.Stop()
		select {
		case <-run.finished:
			result = run.Result()
		case <-settle.C:
			result = CodexRunResult{ExitCode: 1, Stderr: run.stderr.String(), Err: context.DeadlineExceeded}
		}
	}
	exitCode := result.ExitCode
	if result.Err != nil && exitCode == 0 {
		exitCode = 1
	}
	pgid := run.PID()
	return CLIResult{GroupGone: pgid > 0 && waitGroupExit(pgid), ExitCode: exitCode, Stderr: result.Stderr}
}

func lookupExecutable(name string, env []string) (string, error) {
	if env == nil {
		return exec.LookPath(name)
	}
	path, ok := envValue(env, "PATH")
	if !ok {
		return "", exec.ErrNotFound
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", exec.ErrNotFound
}

func envValue(env []string, key string) (string, bool) {
	prefix := key + "="
	for _, entry := range slices.Backward(env) {
		if value, ok := strings.CutPrefix(entry, prefix); ok {
			return value, true
		}
	}
	return "", false
}

type programProcess struct {
	pgid   int
	stdout *os.File
	stop   func(bool) bool
	cmd    *exec.Cmd
	stderr *stderrTail
}

func startProgramCLI(ctx context.Context, spec CLISpec) (*CLIProcess, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stdout, output, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("cannot open CLI output: %w", err)
	}
	defer output.Close()
	// The watcher owns cancellation. WaitDelay only bounds inherited stderr after exit.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), spec.Program, spec.Args...) //nolint:gosec // The owner selects the host executable. No shell is used.
	stderr := new(stderrTail)
	cmd.Dir, cmd.Env = spec.CWD, spec.Env
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = output, stderr, time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: !spec.NewSession, Setsid: spec.NewSession}
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		return nil, err
	}
	p := &programProcess{pgid: cmd.Process.Pid, stdout: stdout, cmd: cmd, stderr: stderr}
	signal := syscall.SIGTERM
	// OAR account login handles SIGINT and stops the detached login process.
	if filepath.Base(spec.Program) == "oar" && len(spec.Args) == 4 && spec.Args[0] == "account" && spec.Args[1] == "login" && spec.Args[3] == "--json" {
		signal = syscall.SIGINT
	}
	p.watchTerm(ctx, stdout, signal)
	return &CLIProcess{Stdout: stdout, PGID: p.pgid, stop: func(graceful bool) CLIResult {
		gone := p.Stop(graceful)
		return CLIResult{GroupGone: gone, ExitCode: p.ExitCode(), Stderr: p.stderr.String()}
	}}, nil
}

// Stop reaps the leader and checks the group. After stdout EOF, allow a short
// interval for the CLI to exit with its own status before sending SIGTERM.
func (p *programProcess) Stop(graceful bool) bool { return p.stop(graceful) }

// ExitCode reports the exit code after Stop. A signal gives code -1.
func (p *programProcess) ExitCode() int { return p.cmd.ProcessState.ExitCode() }

// waitGroupExit lets the new parent reap children without signaling the group again.
func waitGroupExit(group int) bool {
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

// GroupExists reports whether any process remains in the process group.
func GroupExists(group int) bool {
	// A saved group can belong to another process after a restart. Only test for it.
	return !errors.Is(syscall.Kill(-group, 0), syscall.ESRCH)
}

// Give the CLI time to dispose of runtimes in their own process groups.
func (p *programProcess) watchTerm(ctx context.Context, stdout *os.File, signal syscall.Signal) {
	done := make(chan struct{})
	go func() { _ = p.cmd.Wait(); close(done) }()
	stop := sync.OnceValue(func() bool {
		defer stdout.Close()
		select {
		case <-done:
		default:
			_ = p.cmd.Process.Signal(signal)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				_ = syscall.Kill(-p.pgid, syscall.SIGKILL)
				<-done
			}
		}
		return waitGroupExit(p.pgid)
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

type stderrTail []byte

func (b *stderrTail) Write(data []byte) (int, error) {
	const size = StderrLimit
	n := len(data)
	if n >= size {
		*b = append((*b)[:0], data[n-size:]...)
	} else if extra := len(*b) + n - size; extra > 0 {
		*b = (*b)[:copy(*b, (*b)[extra:])]
		*b = append(*b, data...)
	} else {
		*b = append(*b, data...)
	}
	return n, nil
}

// String returns the retained stderr tail as valid UTF-8.
func (b *stderrTail) String() string {
	return strings.ToValidUTF8(string(*b), "?")
}
