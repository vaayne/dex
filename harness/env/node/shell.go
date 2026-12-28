package node

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/harness/env"
)

func (e *ExecutionEnv) shell() (string, error) {
	if e.opts.ShellPath != "" {
		if _, err := os.Stat(e.opts.ShellPath); err == nil {
			return e.opts.ShellPath, nil
		}
		return "", fmt.Errorf("custom shell path not found: %s", e.opts.ShellPath)
	}
	if runtime.GOOS == "windows" {
		for _, varName := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
			if dir := os.Getenv(varName); dir != "" {
				p := filepath.Join(dir, "Git", "bin", "bash.exe")
				if _, err := os.Stat(p); err == nil { //nolint:gosec // standard Windows Git Bash lookup under ProgramFiles
					return p, nil
				}
			}
		}
		if git, err := exec.LookPath("git.exe"); err == nil {
			p := filepath.Join(filepath.Dir(filepath.Dir(git)), "bin", "bash.exe")
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
		return exec.LookPath("bash.exe")
	}
	if _, err := os.Stat("/bin/bash"); err == nil {
		return "/bin/bash", nil
	}
	if bash, err := exec.LookPath("bash"); err == nil {
		return bash, nil
	}
	return "sh", nil
}

type shellChunk struct {
	stream env.ShellStream
	data   []byte
}
type childExit struct {
	err    error
	result env.ProcessExit
}

func (e *ExecutionEnv) Exec(ctx context.Context, command any, o *env.ShellExecOptions) (env.ShellExecResult, error) {
	fail := func(code env.ExecutionErrorCode, message string, cause error) (env.ShellExecResult, error) {
		return env.ShellExecResult{}, env.NewExecutionError(code, message, cause)
	}
	if err := ctx.Err(); err != nil {
		return fail(env.ExecutionErrorAborted, "aborted", err)
	}
	if o == nil {
		o = &env.ShellExecOptions{}
	}
	var timeout time.Duration
	if o.Timeout != nil {
		n := *o.Timeout
		if math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
			return fail(env.ExecutionErrorTimeout, "Invalid timeout: must be a finite number of seconds", nil)
		}
		if n*1000 > math.MaxInt32 {
			return fail(env.ExecutionErrorTimeout, "Invalid timeout: maximum is 2147483.647 seconds", nil)
		}
		timeout = max(time.Millisecond, time.Duration(n*float64(time.Second)))
	}
	var program string
	var args []string
	var shellCommand string
	var viaShell bool
	switch v := command.(type) {
	case string:
		shell, err := e.shell()
		if err != nil {
			return fail(env.ExecutionErrorShellUnavailable, err.Error(), err)
		}
		program, shellCommand, viaShell = shell, v, true
		args = []string{"-c", v}
	case []string:
		if len(v) == 0 {
			return fail(env.ExecutionErrorSpawnError, "Empty argv: no program to run", nil)
		}
		program, args = v[0], v[1:]
	default:
		return fail(env.ExecutionErrorSpawnError, fmt.Sprintf("unsupported command %T", command), nil)
	}
	cwd := e.resolve(o.Cwd)
	if _, err := os.Stat(cwd); err != nil {
		return fail(env.ExecutionErrorSpawnError, fmt.Sprintf("Working directory does not exist: %s\nCannot execute bash commands.", cwd), err)
	}
	program, variables, err := e.program(cwd, program, o.Env, o.InheritEnv)
	if err != nil {
		return env.ShellExecResult{}, err
	}
	var stdin io.Reader
	if o.Stdin != nil {
		stdin = bytes.NewReader(o.Stdin)
	}
	if viaShell && runtime.GOOS == "windows" {
		normalized := strings.ToLower(filepath.Clean(program))
		base := filepath.Base(normalized)
		if normalized == strings.ToLower(filepath.Join(os.Getenv("SystemRoot"), "System32", "bash.exe")) {
			args, stdin = []string{"-s"}, strings.NewReader(shellCommand)
		} else if (base == "bash.exe" || base == "bash") && !strings.Contains(normalized, `\windowsapps\`) {
			variables["PI_SHELL_COMMAND"] = shellCommand
			args = []string{"-c", `eval "$PI_SHELL_COMMAND"`}
		}
	}
	// The pipe readers stay open after Cmd.Wait so a child that inherits stdout
	// or stderr can finish writing after the command itself exits.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), program, args...) //nolint:gosec // execution env runs requested shell/command
	cmd.Dir, cmd.Stdin = cwd, stdin
	cmd.Env = make([]string, 0, len(variables))
	for key, value := range variables {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	configureProcess(cmd)
	stdout, outWrite, err := os.Pipe()
	if err != nil {
		return fail(env.ExecutionErrorSpawnError, err.Error(), err)
	}
	defer stdout.Close()
	stderr, errWrite, err := os.Pipe()
	if err != nil {
		_ = outWrite.Close()
		return fail(env.ExecutionErrorSpawnError, err.Error(), err)
	}
	defer stderr.Close()
	cmd.Stdout, cmd.Stderr = outWrite, errWrite
	e.mu.Lock()
	err = ctx.Err()
	if err == nil {
		err = cmd.Start()
	}
	started := time.Now()
	if err == nil {
		e.children[cmd.Process] = struct{}{}
	}
	e.mu.Unlock()
	_ = outWrite.Close()
	_ = errWrite.Close()
	if err != nil {
		if ctx.Err() != nil {
			return fail(env.ExecutionErrorAborted, "aborted", ctx.Err())
		}
		return fail(env.ExecutionErrorSpawnError, err.Error(), err)
	}
	defer func() { e.mu.Lock(); delete(e.children, cmd.Process); e.mu.Unlock() }()

	drainCtx, stopDrain := context.WithCancel(context.WithoutCancel(ctx))
	defer stopDrain()
	chunks := make(chan shellChunk)
	var readers sync.WaitGroup
	for stream, pipe := range map[env.ShellStream]*os.File{env.ShellStdout: stdout, env.ShellStderr: stderr} {
		readers.Go(func() {
			buffer := make([]byte, 32*1024)
			for {
				n, err := pipe.Read(buffer)
				if n > 0 {
					select {
					case chunks <- shellChunk{stream: stream, data: bytes.Clone(buffer[:n])}:
					case <-drainCtx.Done():
						return
					}
				}
				if err != nil {
					return
				}
			}
		})
	}
	go func() { readers.Wait(); close(chunks) }()
	exits := make(chan childExit, 1)
	go func() {
		err := cmd.Wait()
		exits <- childExit{err: err, result: env.ProcessExit{ExitCode: exitCode(cmd.ProcessState), AfterMs: float64(time.Since(started)) / float64(time.Millisecond)}}
	}()
	decoder := map[env.ShellStream]*env.StreamDecoder{env.ShellStdout: env.NewStreamDecoder(), env.ShellStderr: env.NewStreamDecoder()}
	capture := shellCapture{opts: o}
	var deadline, grace <-chan time.Time
	if timeout > 0 {
		deadline = time.After(timeout - time.Since(started))
	}
	var exit *childExit
	var interrupted *env.ExecutionError
	ctxDone := ctx.Done()
	stop := func() {
		_ = killTree(cmd.Process)
		_ = stdout.Close()
		_ = stderr.Close()
		deadline, ctxDone = nil, nil
	}
	// The post-exit grace interval restarts whenever a descendant still produces output.
	var idle *time.Timer
	resetGrace := func() {
		if idle == nil {
			idle = time.NewTimer(200 * time.Millisecond)
			grace = idle.C
		} else {
			idle.Reset(200 * time.Millisecond)
		}
	}
	defer func() {
		if idle != nil {
			idle.Stop()
		}
	}()
	for exit == nil || chunks != nil {
		select {
		case value := <-exits:
			exit = &value
			exits = nil
			if chunks != nil {
				resetGrace()
			}
		case chunk, ok := <-chunks:
			if !ok {
				chunks = nil
				continue
			}
			text := decoder[chunk.stream].Decode(chunk.data)
			capture.emit(ctx, text, chunk.stream)
			capture.preserve(chunk.data)
			if capture.err != nil {
				stop()
			}
			if exit != nil {
				resetGrace()
			}
		case <-grace:
			_ = stdout.Close()
			_ = stderr.Close()
			grace = nil
		case <-ctxDone:
			interrupted = env.NewExecutionError(env.ExecutionErrorAborted, "aborted", ctx.Err())
			stop()
		case <-deadline:
			interrupted = env.NewExecutionError(env.ExecutionErrorTimeout, fmt.Sprintf("timeout:%g", *o.Timeout), nil)
			if exit != nil {
				interrupted.Exited = &exit.result
			}
			stop()
		}
	}
	for _, stream := range []env.ShellStream{env.ShellStdout, env.ShellStderr} {
		capture.emit(ctx, decoder[stream].End(), stream)
	}
	if capture.file != nil {
		if err := capture.file.Close(); err != nil {
			capture.spillFailed(err)
		}
	}
	if capture.err != nil {
		return env.ShellExecResult{}, capture.err
	}
	if interrupted != nil {
		interrupted.SpillPath = capture.path
		return env.ShellExecResult{}, interrupted
	}
	if exit.err != nil {
		if _, ok := errors.AsType[*exec.ExitError](exit.err); !ok {
			return fail(env.ExecutionErrorSpawnError, exit.err.Error(), exit.err)
		}
	}
	return env.ShellExecResult{ExitCode: exit.result.ExitCode, SpillPath: capture.path}, nil
}

type shellCapture struct {
	opts            *env.ShellExecOptions
	prefix          bytes.Buffer
	file            *os.File
	path            string
	bytes, newlines int64
	err             *env.ExecutionError
}

func (s *shellCapture) emit(ctx context.Context, text string, stream env.ShellStream) {
	if text == "" || s.opts.OnOutput == nil || s.err != nil {
		return
	}
	defer func() {
		if value := recover(); value != nil {
			cause, ok := value.(error)
			if !ok {
				cause = fmt.Errorf("%v", value)
			}
			s.err = env.NewExecutionError(env.ExecutionErrorCallbackError, cause.Error(), cause)
		}
	}()
	s.opts.OnOutput(ctx, text, env.ShellOutputInfo{Stream: stream})
}
func (s *shellCapture) preserve(raw []byte) {
	if s.opts.Spill == nil || s.err != nil {
		return
	}
	if s.file == nil {
		s.bytes += int64(len(raw))
		s.newlines += int64(bytes.Count(raw, []byte{'\n'}))
		lines := s.newlines
		if raw[len(raw)-1] != '\n' {
			lines++
		}
		if s.bytes <= s.opts.Spill.AfterBytes && lines <= s.opts.Spill.AfterLines {
			s.prefix.Write(raw)
			return
		}
		f, err := os.CreateTemp("", "pi-output-*.log")
		if err != nil {
			s.spillFailed(err)
			return
		}
		s.file, s.path = f, f.Name()
		if _, err := s.prefix.WriteTo(f); err != nil {
			s.spillFailed(err)
			return
		}
		s.prefix = bytes.Buffer{}
	}
	if _, err := s.file.Write(raw); err != nil {
		s.spillFailed(err)
	}
}
func (s *shellCapture) spillFailed(err error) {
	if s.err == nil {
		s.err = env.NewExecutionError(env.ExecutionErrorUnknown, "Failed to preserve complete shell output: "+err.Error(), err)
	}
}
func (e *ExecutionEnv) Cleanup(context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for child := range e.children {
		_ = killTree(child)
	}
	clear(e.children)
	return nil
}
func (e *ExecutionEnv) program(cwd, program string, extra map[string]string, inherit *bool) (string, map[string]string, error) {
	variables := make(map[string]string)
	if inherit == nil || *inherit {
		for _, entry := range os.Environ() {
			key, value, _ := strings.Cut(entry, "=")
			variables[key] = value
		}
		maps.Copy(variables, e.opts.ShellEnv)
	}
	maps.Copy(variables, extra)
	if !filepath.IsAbs(program) && !strings.ContainsAny(program, "/\\") {
		path := variables["PATH"]
		if path == "" && runtime.GOOS != "windows" {
			path = "/usr/bin:/bin"
		}
		for _, dir := range filepath.SplitList(path) {
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(cwd, dir)
			}
			if resolved, err := exec.LookPath(filepath.Join(dir, program)); err == nil {
				program = resolved
				break
			}
		}
		if !filepath.IsAbs(program) && runtime.GOOS != "windows" {
			return "", nil, env.NewExecutionError(env.ExecutionErrorSpawnError, fmt.Sprintf("executable %q not found in PATH", program), exec.ErrNotFound)
		}
	}
	return program, variables, nil
}
