// Package vmbudget limits concurrent JavaScript VMs.
package vmbudget

import (
	"errors"
	"path/filepath"
	"runtime"

	"github.com/Pi-in-Go/PiG/codemode"
)

var (
	ErrFull        = errors.New("JavaScript VM budget is full")
	ErrUnavailable = errors.New("JavaScript VMs are not available on iOS")
	workers        = make(chan struct{}, 4)
	pluginWorkers  = make(chan struct{}, 4)
)

// Available is the early check for model code. AcquireWorker decides admission.
func Available() bool { return len(workers) < cap(workers) }

// PluginAvailable is the early check for plugin code. PluginOptions uses the same pool.
func PluginAvailable() bool { return len(pluginWorkers) < cap(pluginWorkers) }

// AcquireWorker admits model code without waiting. PiG releases the slot when the VM exits.
func AcquireWorker() (func(), error) { return acquire(workers) }

func acquire(pool chan struct{}) (func(), error) {
	select {
	case pool <- struct{}{}:
		return func() { <-pool }, nil
	default:
		return nil, ErrFull
	}
}

// Options configures the shared native and CLI code mode pool.
func Options(dataDir string) codemode.SandboxOptions {
	return options(dataDir, AcquireWorker)
}

// PluginOptions configures the leaf pool for Tools, Webhook, Poll, and package inspection.
func PluginOptions(dataDir string) codemode.SandboxOptions {
	return options(dataDir, func() (func(), error) { return acquire(pluginWorkers) })
}

func options(dataDir string, acquireWorker func() (func(), error)) codemode.SandboxOptions {
	opts := codemode.SandboxOptions{
		CacheDir:         filepath.Join(dataDir, "cache", "codemode"),
		MemoryLimitBytes: 32 << 20,
		AcquireWorker:    acquireWorker,
	}
	if runtime.GOOS == "ios" {
		opts.Wasm = func() ([]byte, error) { return nil, ErrUnavailable }
	}
	return opts
}
