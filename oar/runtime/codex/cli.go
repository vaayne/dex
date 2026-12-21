package codex

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/vaayne/dex/oar/cli"
)

// CLIHandler implements the in-process OAR command surface for Codex.
type CLIHandler struct{}

func NewCLIHandler() CLIHandler { return CLIHandler{} }

// Handle runs one `oar` CLI invocation for Codex. The CLI dispatcher calls it
// only for invocations that name the OAR command surface or start with `run`.
func (CLIHandler) Handle(ctx context.Context, spec cli.Spec) (*cli.Process, bool, error) {
	if len(spec.Args) > 0 && spec.Args[0] == "run" {
		proc, err := startCodexRun(ctx, spec)
		return proc, true, err
	}
	command, err := parseCodexVirtualCommand(spec.Args)
	if err != nil {
		return nil, true, err
	}
	proc, err := cli.StartVirtual(ctx, func(ctx context.Context, out, errOut io.Writer) int {
		return runCodexVirtualCommand(ctx, spec, command, out, errOut)
	})
	return proc, true, err
}

func startCodexRun(ctx context.Context, spec cli.Spec) (*cli.Process, error) {
	run, err := ParseRunArgs(spec.Args)
	if err != nil {
		return nil, err
	}
	return StartRun(ctx, spec, run)
}

// StartRun starts one Codex run with parsed arguments.
func StartRun(ctx context.Context, spec cli.Spec, run RunSpec) (*cli.Process, error) {
	if run.Runtime != RuntimeID {
		return nil, fmt.Errorf("oar: runtime %q is not supported; only codex is supported", run.Runtime)
	}
	codexPath, err := findCodexExecutable(spec.Env)
	if err != nil {
		return nil, fmt.Errorf("oar: codex executable unavailable: %w", err)
	}
	return startCodexProcess(ctx, spec, run, codexPath)
}

// RunVirtual runs one Codex probe command and writes its output.
func RunVirtual(ctx context.Context, spec cli.Spec, input cli.VirtualCommand, out, errOut io.Writer) int {
	command := codexVirtualCommand{name: input.Name, json: input.JSON, cwd: input.CWD, timeout: input.Timeout}
	if input.Runtime != "" {
		command.args = []string{input.Runtime}
	}
	return runCodexVirtualCommand(ctx, spec, command, out, errOut)
}

func startCodexProcess(ctx context.Context, spec cli.Spec, runSpec RunSpec, codexPath string) (*cli.Process, error) {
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
	return cli.NewProcess(reader, pgid, func(graceful bool) cli.Result {
		return stopCodexProcess(ctx, run, reader, graceful)
	}), nil
}

func stopCodexProcess(ctx context.Context, run *AppRun, reader *io.PipeReader, graceful bool) cli.Result {
	if !graceful || ctx.Err() != nil {
		_ = reader.Close()
		run.Kill()
	}
	wait := time.NewTimer(3 * time.Second)
	defer wait.Stop()
	var result RunResult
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
			result = RunResult{ExitCode: 1, Stderr: run.stderr.String(), Err: context.DeadlineExceeded}
		}
	}
	exitCode := result.ExitCode
	if result.Err != nil && exitCode == 0 {
		exitCode = 1
	}
	pgid := run.PID()
	return cli.Result{GroupGone: pgid > 0 && cli.WaitGroupExit(pgid), ExitCode: exitCode, Stderr: result.Stderr}
}
