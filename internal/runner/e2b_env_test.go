package runner

import (
	"errors"
	"testing"

	"github.com/vaayne/dex/harness/durable/env"
)

func TestUserGetsNotSupportedForE2BDirectoryFlush(t *testing.T) {
	t.Parallel()
	// Given an E2B execution environment.
	var sandbox env.ExecutionEnv = &e2bExecEnv{cwd: "/work"}

	// When the caller flushes a directory.
	err := sandbox.FlushDir(t.Context(), "dir")

	// Then the error names the resolved path and the unsupported operation.
	if failure, ok := errors.AsType[*env.FileError](err); !ok || failure.Code != env.FileErrorNotSupported || failure.Path != "/work/dir" {
		t.Fatalf("FlushDir(dir) = %v, want FileErrorNotSupported for /work/dir", err)
	}
}
