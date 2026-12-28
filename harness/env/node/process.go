package node

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/vaayne/dex/harness/env"
)

type ProcessOptions struct {
	Argv           []string
	Cwd            string
	Env            map[string]string
	InheritEnv     *bool
	Stdout, Stderr io.Writer
}

// Process owns a child process group. Wait returns after output delivery stops.
type Process struct {
	PID    int
	Stdin  io.WriteCloser
	cancel context.CancelFunc
	done   chan struct{}
	code   int
	err    error
}

func (p *Process) Wait() (int, error) {
	<-p.done
	return p.code, p.err
}

func (p *Process) Close() error {
	p.cancel()
	<-p.done
	return nil
}

func (e *ExecutionEnv) OpenProcess(ctx context.Context, o ProcessOptions) (*Process, error) {
	if len(o.Argv) == 0 {
		return nil, env.NewExecutionError(env.ExecutionErrorSpawnError, "missing program", nil)
	}
	cwd := e.resolve(o.Cwd)
	program, variables, err := e.program(cwd, o.Argv[0], o.Env, o.InheritEnv)
	if err != nil {
		return nil, err
	}
	run, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(run, program, o.Argv[1:]...) //nolint:gosec // The caller supplies the program and arguments.
	cmd.Dir = cwd
	cmd.Env = []string{}
	for key, value := range variables {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	cmd.Stdout, cmd.Stderr = o.Stdout, o.Stderr
	configureProcess(cmd)
	cmd.Cancel = func() error { return killTree(cmd.Process) }
	cmd.WaitDelay = time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	e.mu.Lock()
	err = cmd.Start()
	if err == nil {
		e.children[cmd.Process] = struct{}{}
	}
	e.mu.Unlock()
	if err != nil {
		cancel()
		_ = stdin.Close()
		return nil, env.NewExecutionError(env.ExecutionErrorSpawnError, err.Error(), err)
	}
	p := &Process{PID: cmd.Process.Pid, Stdin: stdin, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		defer cancel()
		err := cmd.Wait()
		e.mu.Lock()
		delete(e.children, cmd.Process)
		e.mu.Unlock()
		p.code = exitCode(cmd.ProcessState)
		if run.Err() != nil {
			p.err = run.Err()
		} else if _, ok := errors.AsType[*exec.ExitError](err); !ok && !errors.Is(err, os.ErrProcessDone) {
			p.err = err
		}
	}()
	return p, nil
}
