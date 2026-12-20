package engine

import (
	"context"
	"io"

	"github.com/recally-io/dex/oar"
)

// GoOARRuntime is the native runner report consumed by engine integrations.
type GoOARRuntime = oar.Runtime

func DetectGoOAR(ctx context.Context) ([]GoOARRuntime, error) { return oar.Detect(ctx) }

// StartGoOAR preserves command arguments, working directory, stdout and stderr.
func StartGoOAR(ctx context.Context, runtime, command string, args []string, cwd string, env []string) (*oar.Process, error) {
	return oar.StartProcess(ctx, oar.CommandSpec{Runtime: runtime, Command: command, Args: args, CWD: cwd, Env: env})
}

func RelayGoOAR(ctx context.Context, runtime, cwd, sessionID string, stdout io.Reader, transcript io.Writer) error {
	return oar.Relay(ctx, runtime, cwd, sessionID, stdout, transcript)
}
