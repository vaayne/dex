package cli

import (
	"context"
	"errors"
	"path/filepath"
)

// Handler handles the in-process OAR command surface for one runtime.
type Handler interface {
	// Handle starts one OAR CLI invocation. handled reports whether this handler
	// owns the invocation; false lets the next registered runtime handle it.
	Handle(ctx context.Context, spec Spec) (proc *Process, handled bool, err error)
}

// IsCLIProgram reports whether program names the in-process Go OAR command surface.
func IsCLIProgram(program string) bool {
	base := filepath.Base(program)
	return base == "oar" || base == "oar.exe"
}

// Start dispatches OAR CLI invocations to the registered runtime handlers. Other
// programs keep the normal host process path used by generic Runner spawn calls.
func Start(ctx context.Context, spec Spec, handlers ...Handler) (*Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if IsCLIProgram(spec.Program) || len(spec.Args) > 0 && spec.Args[0] == "run" {
		for _, handler := range handlers {
			if handler == nil {
				continue
			}
			proc, handled, err := handler.Handle(ctx, spec)
			if handled {
				return proc, err
			}
		}
		return nil, errors.New("oar: no installed runtime handled the command")
	}
	return startProgram(ctx, spec)
}
