package outbound

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/durable/env"
	"github.com/recally-io/dex/internal/acpproc"
	"github.com/sourcegraph/jsonrpc2"
)

var errInputBackpressure = errors.New("runner input queue is full; process canceled")

// The socket reader and the spawn worker access input with machine.mu held.
type machineCall struct {
	stop  context.CancelCauseFunc
	input *byteQueue
}

func (c *machineCall) receiveInput(req *jsonrpc2.Request) {
	if c.input == nil {
		return
	}
	var input InputParams
	if err := decode(req.Params, &input); err != nil || len(input.Data) > maxSpawnChunk {
		c.input = nil
		c.stop(errors.New("invalid runner input chunk"))
		return
	}
	if len(input.Data) != 0 && !c.input.push(input.Data) {
		c.input = nil
		c.stop(errInputBackpressure)
		return
	}
	if input.EOF {
		close(c.input.chunks)
		c.input = nil
	}
}

func (m *machine) spawn(ctx context.Context, conn *jsonrpc2.Conn, params SpawnParams, call *machineCall) (SpawnResult, error) {
	if params.BlockGroup < 0 {
		return SpawnResult{}, errors.New("invalid previous ACP process group")
	}
	if params.BlockGroup != 0 && acpproc.GroupExists(params.BlockGroup) {
		return SpawnResult{}, env.NewFileError(env.FileErrorCode(CodeProcessRunning), "the previous ACP process has not exited", "", nil)
	}
	cwd, err := m.local.CanonicalPath(ctx, params.Cwd)
	if err != nil {
		return SpawnResult{}, err
	}
	dirs := acpproc.ExecutablePath(m.path, cwd)
	program, err := acpproc.FindProgram(params.Command, dirs)
	if err != nil {
		return SpawnResult{}, fmt.Errorf("cannot find the ACP executable: %w", err)
	}
	environment := []string{"HOME=" + m.home, "PATH=" + strings.Join(dirs, string(os.PathListSeparator))}
	for _, key := range []string{"TMPDIR", "USER", "LOGNAME", "LANG"} {
		if value, ok := os.LookupEnv(key); ok {
			environment = append(environment, key+"="+value)
		}
	}
	proc, err := acpproc.Start(ctx, acpproc.Spec{Program: program, Args: acpproc.Args(program), Cwd: cwd, Env: environment})
	if err != nil {
		return SpawnResult{}, err
	}
	input := newByteQueue()
	m.mu.Lock()
	call.input = input
	m.mu.Unlock()
	if err := conn.Notify(ctx, MethodSpawned, SpawnedParams{Identity: params.Identity, Pgid: proc.Pgid}); err != nil {
		proc.Stop(false)
		return SpawnResult{}, err
	}

	inputDone, outputDone := make(chan struct{}), make(chan struct{})
	inputCtx, stopInput := context.WithCancel(ctx)
	defer stopInput()
	go func() {
		defer close(inputDone)
		if err := writeSpawnInput(inputCtx, proc.Stdin, input); err != nil && !errors.Is(err, os.ErrClosed) {
			call.stop(fmt.Errorf("cannot write ACP input: %w", err))
		}
	}()
	go func() {
		defer close(outputDone)
		if err := sendSpawnOutput(ctx, conn, params.Identity, proc.Stdout); err != nil {
			call.stop(err)
		}
	}()

	var graceful bool
	select {
	case <-ctx.Done():
	case <-inputDone:
		graceful = true
	case <-outputDone:
		// Stdout can close just before exit. Give the CLI time to exit on its own.
		grace := time.NewTimer(acpproc.SaveGrace)
		defer grace.Stop()
		select {
		case <-ctx.Done():
		case <-inputDone:
			graceful = true
		case <-grace.C:
		}
	}
	result := SpawnResult{GroupGone: proc.Stop(graceful), ExitCode: proc.ExitCode()}
	m.mu.Lock()
	call.input = nil
	m.mu.Unlock()
	stopInput()
	<-inputDone
	<-outputDone
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		return SpawnResult{}, cause
	}
	return result, nil
}

func writeSpawnInput(ctx context.Context, stdin io.Writer, input *byteQueue) error {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return nil
		case data, ok := <-input.chunks:
			if !ok {
				return nil
			}
			input.consume(data)
			if _, err := stdin.Write(data); err != nil {
				return err
			}
		}
	}
	return nil
}

func sendSpawnOutput(ctx context.Context, conn *jsonrpc2.Conn, id Identity, stdout io.Reader) error {
	buf := make([]byte, maxSpawnChunk)
	for ctx.Err() == nil {
		n, err := stdout.Read(buf)
		if n > 0 {
			if err := conn.Notify(ctx, MethodStdout, StdoutParams{Identity: id, Data: buf[:n]}); err != nil {
				return err
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) {
				return nil
			}
			return fmt.Errorf("cannot read ACP output: %w", err)
		}
	}
	return nil
}
