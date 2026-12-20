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
	if err := os.WriteFile(codex, []byte("#!/bin/sh\nprintf '%s\\n' '{\"type\":\"text_delta\",\"body\":{\"text\":\"hello\"}}'\nprintf '%s\\n' 'diagnostic' >&2\nexit 7\n"), 0o700); err != nil {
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
	errOut, err := io.ReadAll(proc.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	exitCode, waitErr := proc.Wait()
	if exitCode != 7 || waitErr == nil || !strings.Contains(string(out), "text_delta") || !strings.Contains(string(errOut), "diagnostic") {
		t.Fatalf("stdout/stderr/exit = %q/%q, %d, %v", out, errOut, exitCode, waitErr)
	}
	var transcript strings.Builder
	if err := RelayGoOAR(t.Context(), "codex", dir, "s1", strings.NewReader(string(out)), &transcript); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(transcript.String(), `"kind":"record"`) {
		t.Fatalf("missing record: %s", transcript.String())
	}
}

func TestEngineNeverHandsOARArgsToNativeProvider(t *testing.T) {
	dir := t.TempDir()
	// A real codex on PATH must not receive OAR CLI arguments such as "run --json".
	called := filepath.Join(dir, "native-called")
	codex := filepath.Join(dir, "codex")
	if err := os.WriteFile(codex, []byte("#!/bin/sh\necho \"$@\" >> "+called+"\nexit 9\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	// The configured OAR command is a fixture shell script, like the engine tests.
	oar := filepath.Join(dir, "custom-cli")
	if err := os.WriteFile(oar, []byte("#!/bin/sh\nprintf '%s\\n' '{\"kind\":\"frame\",\"sessionId\":\"s1\",\"body\":{\"events\":[{\"kind\":\"text_delta\",\"text\":\"ok\"}]}}'\nprintf '%s\\n' '{\"outcome\":{\"kind\":\"completed\"}}'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	binding := CLIBinding{Command: oar, Runtime: "codex", Cwd: dir, local: localCLILauncher{program: oar, env: os.Environ()}}
	proc, err := binding.start(t.Context(), []string{"run", "--json", "--", "codex", "hello"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(proc.stdout)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "text_delta") {
		t.Fatalf("configured OAR command did not run: %q", out)
	}
	result := proc.stop(true)
	if result.ExitCode != 0 {
		t.Fatalf("stop = %+v", result)
	}
	if _, err := os.Stat(called); !os.IsNotExist(err) {
		t.Fatal("native codex was started with OAR CLI arguments")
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

func TestGoOARAgyProcessLifecycle(t *testing.T) {
	dir := t.TempDir()
	agy := filepath.Join(dir, "agy")
	if err := os.WriteFile(agy, []byte("#!/bin/sh\nprintf '%s\\n' '{\"type\":\"message\",\"result\":\"OK\"}'\nprintf '%s\\n' 'agy diagnostic' >&2\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	proc, err := StartGoOAR(t.Context(), "agy", agy, []string{"--output-format", "stream-json"}, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, readErr := io.ReadAll(proc.Stdout)
	errOut, errRead := io.ReadAll(proc.Stderr)
	exitCode, waitErr := proc.Wait()
	if readErr != nil || errRead != nil || waitErr != nil || exitCode != 0 {
		t.Fatalf("agy process: stdout=%q stderr=%q exit=%d wait=%v read=%v/%v", out, errOut, exitCode, waitErr, readErr, errRead)
	}
	if !strings.Contains(string(out), "OK") || !strings.Contains(string(errOut), "agy diagnostic") {
		t.Fatalf("agy output=%q stderr=%q", out, errOut)
	}
	var transcript strings.Builder
	if err := RelayGoOAR(t.Context(), "agy", dir, "agy-session", strings.NewReader(string(out)), &transcript); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(transcript.String(), `"sessionId":"agy-session"`) {
		t.Fatalf("transcript=%s", transcript.String())
	}
}
