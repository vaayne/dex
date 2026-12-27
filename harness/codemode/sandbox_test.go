package codemode_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/codemode"
)

func TestUserScriptTimeoutReleasesWorker(t *testing.T) {
	t.Parallel()
	var active atomic.Int32
	sandbox, err := codemode.NewSandbox(codemode.SandboxOptions{
		TimeoutMs: 200,
		AcquireWorker: func() (func(), error) {
			active.Add(1)
			return func() { active.Add(-1) }, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	run, err := sandbox.Start(ctx, "for (;;) {}", codemode.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	timed, done := run.Result()
	run.Close()
	if ctx.Err() != nil || !done || timed.Error == nil || timed.Error.Kind != codemode.ErrorTimeout || active.Load() != 0 {
		t.Fatalf("host timeout: %+v, workers=%d", timed, active.Load())
	}
	timedOut, err := sandbox.Execute(t.Context(), "for (;;) {}", codemode.ExecuteOptions{TimeoutMs: 200})
	if err != nil || timedOut.OK || timedOut.Error == nil || timedOut.Error.Kind != codemode.ErrorTimeout {
		t.Fatalf("timed out script = %+v, %v", timedOut, err)
	}
	if active.Load() != 0 {
		t.Fatal("timed out script retained its worker")
	}
	result, err := sandbox.Execute(t.Context(), "return 42", codemode.ExecuteOptions{TimeoutMs: 10_000})
	if err != nil || !result.OK || string(result.Value) != "42" || active.Load() != 0 {
		t.Fatalf("next script = %+v, %v; active workers = %d", result, err, active.Load())
	}
}

func TestSandboxHeapAndCapabilityLimits(t *testing.T) {
	t.Parallel()
	s, err := codemode.NewSandbox(codemode.SandboxOptions{MemoryLimitBytes: 4 << 20, TimeoutMs: 5000})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	result, err := s.Execute(t.Context(), "const a=[];for(let i=0;i<500000;i++) a.push({i});return a.length", codemode.ExecuteOptions{})
	if err != nil || result.OK || result.Error == nil || result.Error.Kind != codemode.ErrorSandbox || !strings.Contains(result.Error.Message, "memory limit exceeded") {
		t.Fatalf("heap limit: %+v, %v", result, err)
	}
	result, err = s.Execute(t.Context(), "return [typeof fetch,typeof process,typeof require,typeof models]", codemode.ExecuteOptions{})
	if err != nil || !result.OK || string(result.Value) != `["undefined","undefined","undefined","undefined"]` {
		t.Fatalf("unconfigured sandbox: %+v, %v", result, err)
	}
}
