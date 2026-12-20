package engine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGoOARProcessLifecycle(t *testing.T) {
	dir := t.TempDir()
	codex := filepath.Join(dir, "codex")
	if err := os.WriteFile(codex, []byte("#!/bin/sh\nprintf '%s\\n' '{\"type\":\"text_delta\",\"body\":{\"text\":\"hello\"}}'\nexit 7\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	runtimes, err := DetectGoOAR(t.Context())
	if err != nil || len(runtimes) == 0 || !runtimes[0].Available {
		t.Fatalf("detect codex: %v %#v", err, runtimes)
	}
	proc, err := StartGoOAR(t.Context(), "codex", codex, nil, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(proc.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	exitCode, waitErr := proc.Wait()
	if exitCode != 7 || waitErr == nil || !strings.Contains(string(out), "text_delta") {
		t.Fatalf("stdout/exit = %q, %d, %v", out, exitCode, waitErr)
	}
	var transcript strings.Builder
	if err := RelayGoOAR(t.Context(), "codex", dir, "s1", strings.NewReader(string(out)), &transcript); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(transcript.String(), `"kind":"record"`) {
		t.Fatalf("missing record: %s", transcript.String())
	}
}

func TestGoOARProcessCancellation(t *testing.T) {
	dir := t.TempDir()
	codex := filepath.Join(dir, "codex")
	if err := os.WriteFile(codex, []byte("#!/bin/sh\nsleep 10\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	ctx, cancel := context.WithCancel(t.Context())
	proc, err := StartGoOAR(ctx, "codex", codex, nil, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	done := make(chan struct{})
	go func() {
		_, _ = proc.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("process did not stop after cancellation")
	}
}
