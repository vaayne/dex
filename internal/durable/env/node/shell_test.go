//go:build !windows

package node_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/durable/env"
	"github.com/vaayne/dex/internal/durable/env/node"
)

func TestUserLocalShellCancelStopsRunningCommand(t *testing.T) {
	t.Parallel()
	local := node.NewNodeExecutionEnv(node.ExecutionEnvOptions{Cwd: t.TempDir(), ShellPath: "/bin/sh"})
	defer func() { _ = local.Cleanup(context.Background()) }()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := local.Exec(ctx, "printf 'ready\n'; sleep 60", &env.ShellExecOptions{
			OnOutput: func(_ context.Context, text string, _ env.ShellOutputInfo) {
				if strings.Contains(text, "ready") {
					cancel()
				}
			},
		})
		finished <- err
	}()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("canceled shell command did not stop")
	}

	result, err := local.Exec(t.Context(), "exit 7", nil)
	if err != nil || result.ExitCode != 7 {
		t.Fatalf("next local command result = %+v, %v", result, err)
	}
}
