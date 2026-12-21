// Package oar exposes Dex's in-process OAR CLI facade.
package oar

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/vaayne/dex/oar/cli"
	"github.com/vaayne/dex/oar/runtime"
	"github.com/vaayne/dex/oar/runtime/antigravity"
	"github.com/vaayne/dex/oar/runtime/codex"
)

const StderrLimit = cli.StderrLimit

// CodexResumeRefused prefixes a thread/resume failure. The prompt was not
// submitted, so the caller can retry the turn in a fresh thread with history.
const CodexResumeRefused = codex.ResumeRefused

var ErrNotFound = runtime.ErrNotFound

type CLISpec = cli.Spec
type CLIProcess = cli.Process
type CLIResult = cli.Result

func GroupExists(group int) bool { return cli.GroupExists(group) }

func IsCLIProgram(program string) bool { return cli.IsCLIProgram(program) }

// StartCLI dispatches an OAR CLI invocation to the installed runtime handlers.
func StartCLI(ctx context.Context, spec CLISpec) (*CLIProcess, error) {
	return cli.Start(ctx, spec, dispatchHandler{})
}

type dispatchHandler struct{}

func (dispatchHandler) Handle(ctx context.Context, spec cli.Spec) (*cli.Process, bool, error) {
	if len(spec.Args) > 0 && spec.Args[0] == "run" {
		run, err := cli.ParseRunArgs(spec.Args)
		if err != nil {
			return nil, true, err
		}
		switch run.Runtime {
		case codex.RuntimeID:
			proc, err := codex.StartRun(ctx, spec, run)
			return proc, true, err
		case antigravity.RuntimeID:
			proc, err := antigravity.StartRun(ctx, spec, run)
			return proc, true, err
		default:
			return nil, true, fmt.Errorf("oar: runtime %q is not supported", run.Runtime)
		}
	}
	command, err := cli.ParseVirtualCommand(spec.Args)
	if err != nil {
		return nil, true, err
	}
	if command.Runtime != "" && !supportedRuntime(command.Runtime) {
		return nil, true, fmt.Errorf("oar: runtime %q is not supported", command.Runtime)
	}
	proc, err := cli.StartVirtual(ctx, func(ctx context.Context, out, errOut io.Writer) int {
		return runVirtual(ctx, spec, command, out, errOut)
	})
	return proc, true, err
}

func supportedRuntime(id string) bool {
	return id == codex.RuntimeID || id == antigravity.RuntimeID
}

func runVirtual(ctx context.Context, spec cli.Spec, command cli.VirtualCommand, out, errOut io.Writer) int {
	if command.Runtime == "" {
		switch command.Name {
		case "installation", "models", "account status", "account usage":
			rows := make([]json.RawMessage, 0, 2)
			exit := 0
			for _, runtimeID := range []string{codex.RuntimeID, antigravity.RuntimeID} {
				var buffer bytes.Buffer
				code := runRuntimeVirtual(ctx, spec, command.WithRuntime(runtimeID), &buffer, errOut)
				if code != 0 && exit == 0 {
					exit = code
				}
				var items []json.RawMessage
				if err := json.Unmarshal(buffer.Bytes(), &items); err != nil {
					_, _ = io.WriteString(errOut, "OAR returned invalid runtime reports\n")
					return 1
				}
				rows = append(rows, items...)
			}
			data, err := json.Marshal(rows)
			if err != nil {
				return 1
			}
			_, _ = out.Write(append(data, '\n'))
			return exit
		default:
			_, _ = io.WriteString(errOut, "oar: choose one runtime\n")
			return 1
		}
	}
	return runRuntimeVirtual(ctx, spec, command, out, errOut)
}

func runRuntimeVirtual(ctx context.Context, spec cli.Spec, command cli.VirtualCommand, out, errOut io.Writer) int {
	switch command.Runtime {
	case codex.RuntimeID:
		return codex.RunVirtual(ctx, spec, command, out, errOut)
	case antigravity.RuntimeID:
		return antigravity.RunVirtual(ctx, spec, command, out, errOut)
	default:
		_, _ = io.WriteString(errOut, fmt.Sprintf("oar: runtime %q is not supported\n", command.Runtime))
		return 1
	}
}
