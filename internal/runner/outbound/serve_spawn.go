package outbound

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/MichaelKinsy/PiG/durable/env"
	"github.com/sourcegraph/jsonrpc2"
	"github.com/vaayne/dex/internal/cliproc"
	"github.com/vaayne/dex/oar"
)

func (m *machine) spawn(ctx context.Context, conn *jsonrpc2.Conn, params SpawnParams) (SpawnResult, error) {
	if params.BlockGroup < 0 {
		return SpawnResult{}, errors.New("invalid previous CLI process group")
	}
	if params.BlockGroup != 0 && oar.GroupExists(params.BlockGroup) {
		return SpawnResult{}, env.NewFileError(env.FileErrorCode(CodeProcessRunning), "the previous CLI process has not exited", "", nil)
	}
	cwd, err := m.local.CanonicalPath(ctx, params.Cwd)
	if err != nil {
		return SpawnResult{}, err
	}
	command := params.Command
	if command == "" && len(params.Args) > 0 && params.Args[0] == "run" {
		command = "oar"
	}
	dirs := cliproc.ExecutablePath(m.path, cwd)
	lookup := func(key string) (string, bool) {
		if key == "HOME" {
			return m.home, true
		}
		return os.LookupEnv(key)
	}
	var program string
	var environment []string
	if oar.IsCLIProgram(command) {
		program, environment = command, cliproc.Environment(dirs, lookup)
	} else {
		program, environment, err = cliproc.ResolveProgram(command, dirs, lookup)
		if err != nil {
			return SpawnResult{}, fmt.Errorf("cannot find the CLI executable: %w", err)
		}
	}
	proc, err := oar.StartCLI(ctx, oar.CLISpec{Program: program, Args: params.Args, CWD: cwd, Env: environment})
	if err != nil {
		return SpawnResult{}, err
	}
	if err := conn.Notify(ctx, MethodSpawned, SpawnedParams{Identity: params.Identity, Pgid: proc.PGID}); err != nil {
		proc.Stop(false)
		return SpawnResult{}, err
	}

	err = sendSpawnOutput(ctx, conn, params.Identity, proc.Stdout)
	result := proc.Stop(err == nil)
	if err != nil {
		return SpawnResult{}, err
	}
	return SpawnResult{GroupGone: result.GroupGone, ExitCode: result.ExitCode, Stderr: result.Stderr}, nil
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
			return fmt.Errorf("cannot read CLI output: %w", err)
		}
	}
	return nil
}
