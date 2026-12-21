package antigravity

import (
	"context"
	"fmt"
	"io"

	"github.com/vaayne/dex/oar/cli"
)

// CLIHandler implements the in-process OAR command surface for Antigravity.
type CLIHandler struct{}

func NewCLIHandler() CLIHandler { return CLIHandler{} }

// Handle runs one `oar` CLI invocation for Antigravity.
func (CLIHandler) Handle(ctx context.Context, spec cli.Spec) (*cli.Process, bool, error) {
	if len(spec.Args) > 0 && spec.Args[0] == "run" {
		run, err := cli.ParseRunArgs(spec.Args)
		if err != nil {
			return nil, true, err
		}
		if run.Runtime != RuntimeID {
			return nil, true, fmt.Errorf("oar: runtime %q is not supported; only antigravity is supported", run.Runtime)
		}
		proc, err := StartRun(ctx, spec, run)
		return proc, true, err
	}
	command, err := cli.ParseVirtualCommand(spec.Args)
	if err != nil {
		return nil, true, err
	}
	if command.Runtime != "" && command.Runtime != RuntimeID {
		return nil, true, fmt.Errorf("oar: runtime %q is not supported; only antigravity is supported", command.Runtime)
	}
	proc, err := cli.StartVirtual(ctx, func(ctx context.Context, out, errOut io.Writer) int {
		return RunVirtual(ctx, spec, command, out, errOut)
	})
	return proc, true, err
}
