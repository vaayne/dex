// Package vmbudget limits concurrent JavaScript VMs.
package vmbudget

import (
	"errors"
	"runtime"

	"github.com/vaayne/dex/internal/codemode"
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

// AcquireWorker admits model code without waiting. The sandbox releases the slot when the VM exits.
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
func Options(_ string) codemode.SandboxOptions {
	return options(AcquireWorker)
}

// PluginOptions configures the leaf pool for Tools, Webhook, Poll, and package inspection.
func PluginOptions(_ string) codemode.SandboxOptions {
	return options(func() (func(), error) { return acquire(pluginWorkers) })
}

func options(acquireWorker func() (func(), error)) codemode.SandboxOptions {
	opts := codemode.SandboxOptions{
		MemoryLimitBytes: 32 << 20,
		AcquireWorker:    acquireWorker,
	}
	if runtime.GOOS == "ios" {
		opts.Unavailable = ErrUnavailable
	}
	return opts
}
