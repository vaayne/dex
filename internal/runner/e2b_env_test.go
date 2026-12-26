package runner

import (
	"errors"
	"testing"

	"github.com/Pi-in-Go/PiG/durable/env"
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

func TestUserGetsNotSupportedForRemoteFileSearch(t *testing.T) {
	t.Parallel()
	// Given remote environments without a search service.
	for name, remote := range map[string]env.ExecutionEnv{
		"e2b":    &e2bExecEnv{cwd: "/work"},
		"runner": &runnerEnv{cwd: "/work", handle: &runnerHandle{}},
	} {
		// When completion requests a search below the working directory.
		search, err := remote.OpenFileSearch(t.Context(), "dir", nil)

		// Then the caller can detect the missing capability and the target path.
		if failure, ok := errors.AsType[*env.FileError](err); search != nil || !ok || failure.Code != env.FileErrorNotSupported || failure.Path != "/work/dir" {
			t.Errorf("%s OpenFileSearch(dir) = %v, %v, want nil and FileErrorNotSupported for /work/dir", name, search, err)
		}
	}
}
