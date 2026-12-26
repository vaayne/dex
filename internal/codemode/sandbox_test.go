package codemode_test

import (
	"sync/atomic"
	"testing"

	"github.com/vaayne/dex/internal/codemode"
)

func TestUserScriptTimeoutReleasesWorker(t *testing.T) {
	t.Parallel()
	var active atomic.Int32
	sandbox, err := codemode.NewSandbox(codemode.SandboxOptions{
		AcquireWorker: func() (func(), error) {
			active.Add(1)
			return func() { active.Add(-1) }, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close()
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
