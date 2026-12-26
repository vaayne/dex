package node_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/durable/env"
	"github.com/vaayne/dex/internal/durable/env/node"
)

func TestUserWatchMissingFile(t *testing.T) {
	t.Parallel()
	for _, mode := range []env.WatchMode{env.WatchNative, env.WatchPolling} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := filepath.Join(dir, "nested", "input.txt")
			local := node.NewNodeExecutionEnv(node.ExecutionEnvOptions{
				Cwd:   dir,
				Watch: node.WatchOptions{Mode: mode, PollInterval: 10 * time.Millisecond},
			})
			changes := make(chan env.FileChange, 32)
			watch, err := local.Watch(t.Context(), []env.WatchTarget{{Path: path}}, func(change env.FileChange) {
				select {
				case changes <- change:
				default:
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := watch.Stop(context.Background()); err != nil {
					t.Error(err)
				}
			})
			if got := watch.Mode(); got != mode {
				t.Fatalf("watch mode = %s, want %s", got, mode)
			}

			if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
				t.Fatal(err)
			}
			deadline := time.After(10 * time.Second)
			for {
				select {
				case change := <-changes:
					if paths, ok := change.(env.FileChangePaths); ok && slices.Contains(paths.Paths, path) {
						return
					}
				case <-deadline:
					t.Fatalf("watch did not report creation of %s", path)
				}
			}
		})
	}
}
