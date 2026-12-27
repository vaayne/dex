//go:build !windows

package node_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/env/node"
)

func TestProcessPipesExitAndCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	fs := node.NewNodeExecutionEnv(node.ExecutionEnvOptions{Cwd: t.TempDir()})
	var data bytes.Buffer
	child, err := fs.OpenProcess(ctx, node.ProcessOptions{Argv: []string{"sh", "-c", "cat; exit 7"}, Stdout: &data, InheritEnv: new(false)})
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	if _, err := io.WriteString(child.Stdin, "one\x00two"); err != nil {
		t.Fatal(err)
	}
	if err := child.Stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if code, err := child.Wait(); code != 7 || err != nil || data.String() != "one\x00two" {
		t.Fatalf("exit %d, output %q, err %v", code, data.String(), err)
	}
	run, stop := context.WithCancel(ctx)
	defer stop()
	child, err = fs.OpenProcess(run, node.ProcessOptions{Argv: []string{"cat"}})
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	stop()
	if _, err := child.Wait(); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}
