// Package vmbudget shares worker admission between model code and plugins.
package vmbudget

import (
	"errors"
	"path/filepath"
	"runtime"

	"github.com/MichaelKinsy/PiG/codemode"
)

var (
	ErrFull        = errors.New("JavaScript VM budget is full")
	ErrUnavailable = errors.New("JavaScript VMs are not available on iOS")
	workers        = make(chan struct{}, 4)
)

// Available is an early check. AcquireWorker makes the admission decision.
func Available() bool { return len(workers) < cap(workers) }

// AcquireWorker does not wait. PiG releases the slot when the VM exits.
func AcquireWorker() (func(), error) {
	select {
	case workers <- struct{}{}:
		return func() { <-workers }, nil
	default:
		return nil, ErrFull
	}
}

// Options gives both sandboxes the same compiler cache and heap limit.
func Options(dataDir string) codemode.SandboxOptions {
	opts := codemode.SandboxOptions{
		CacheDir:         filepath.Join(dataDir, "cache", "codemode"),
		MemoryLimitBytes: 32 << 20,
		AcquireWorker:    AcquireWorker,
	}
	if runtime.GOOS == "ios" {
		// Refuse before PiG creates a compiler runtime. Keep the model tool registered.
		opts.Wasm = func() ([]byte, error) { return nil, ErrUnavailable }
	}
	return opts
}
