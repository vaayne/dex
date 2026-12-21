// Package oar exposes Dex's in-process OAR CLI facade.
package oar

import (
	"context"

	"github.com/vaayne/dex/oar/cli"
	"github.com/vaayne/dex/oar/runtime"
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
	return cli.Start(ctx, spec, codex.NewCLIHandler())
}
