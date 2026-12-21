package runner

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/voyage"
)

func writeExecutable(t *testing.T, dir, name, script string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDetectReportsVersionsCapabilitiesAndDeclarations(t *testing.T) {
	dir := t.TempDir()
	writeExecutable(t, dir, "codex", "#!/bin/sh\necho 'codex-cli 0.178.0'\n")
	writeExecutable(t, dir, "agy", "#!/bin/sh\necho '1.5.32'\n")
	t.Setenv("PATH", dir)
	runtimes, err := Detect(t.Context())
	if err != nil || len(runtimes) != 2 {
		t.Fatalf("detect = %+v %v", runtimes, err)
	}
	codex, agy := runtimes[0], runtimes[1]
	if codex.ID != "codex" || codex.Version != "0.178.0" || !codex.Available || codex.Command != filepath.Join(dir, "codex") {
		t.Fatalf("codex runtime = %+v", codex)
	}
	if codex.SessionCapabilities == nil || codex.SessionCapabilities.Attribution != contract.AttributionNested || !codex.SessionCapabilities.Queue.Durable {
		t.Fatalf("codex session capabilities = %+v", codex.SessionCapabilities)
	}
	if codex.Declaration == nil || codex.Declaration.ManualCompaction == nil || codex.Declaration.ManualCompaction.Kind != "supported" || codex.Declaration.ManualCompaction.ActiveTurn != "reject" {
		t.Fatalf("codex declaration = %+v", codex.Declaration)
	}
	if !contains(codex.Capabilities, "compact") || !contains(codex.Capabilities, "goal_set") {
		t.Fatalf("codex capabilities = %v", codex.Capabilities)
	}
	if agy.ID != "antigravity" || agy.Version != "1.5.32" || agy.SessionCapabilities == nil || agy.SessionCapabilities.Attribution != contract.AttributionOpaque || agy.SessionCapabilities.Queue.Durable {
		t.Fatalf("antigravity runtime = %+v", agy)
	}
	if agy.Declaration == nil || agy.Declaration.ManualCompaction == nil || agy.Declaration.ManualCompaction.Kind != "unsupported" || agy.Declaration.ManualCompaction.Reason == "" {
		t.Fatalf("agy declaration = %+v", agy.Declaration)
	}
	if contains(agy.Capabilities, "compact") || contains(agy.Capabilities, "goal_set") || contains(agy.Capabilities, "goal_read") || contains(agy.Capabilities, "goal_clear") || contains(agy.Capabilities, "stop_task") {
		t.Fatalf("antigravity capabilities = %v", agy.Capabilities)
	}
	if !contains(agy.Capabilities, "steer") || !contains(agy.Capabilities, "queue") {
		t.Fatalf("antigravity capabilities missing steer/queue: %v", agy.Capabilities)
	}
}

func TestStartProcessValidationAndLifecycle(t *testing.T) {
	dir := t.TempDir()
	codex := writeExecutable(t, dir, "codex", "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'codex-cli 0.178.0'; exit 0; fi\nprintf 'arg:%s\\n' \"$@\"\nprintf 'cwd:%s\\n' \"$PWD\"\necho diag >&2\nexit 7\n")
	t.Setenv("PATH", dir)
	if _, err := StartProcess(t.Context(), CommandSpec{Runtime: "other"}); err == nil {
		t.Fatal("unknown runtime accepted")
	}
	if _, err := StartProcess(t.Context(), CommandSpec{Runtime: "codex", Command: "/bin/sh"}); err == nil {
		t.Fatal("mismatched command accepted")
	}
	if _, err := StartProcess(t.Context(), CommandSpec{Runtime: "codex", Command: codex, Args: []string{"a\x00b"}}); err == nil {
		t.Fatal("NUL argument accepted")
	}
	proc, err := StartProcess(t.Context(), CommandSpec{Runtime: "codex", Command: codex, Args: []string{"--flag", "value"}, CWD: dir, Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	out, err := readAll(proc.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := readAll(proc.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	exitCode, waitErr := proc.Wait()
	if exitCode != 7 || waitErr == nil {
		t.Fatalf("exit code = %d err=%v", exitCode, waitErr)
	}
	text := string(out)
	if !strings.Contains(text, "arg:--flag\narg:value") || !strings.Contains(text, "cwd:"+resolveDir(t, dir)) {
		t.Fatalf("stdout = %q", text)
	}
	if strings.TrimSpace(string(diag)) != "diag" {
		t.Fatalf("stderr = %q", diag)
	}
	if got := voyage.ExitStatus(waitErr); got != "exit_7" {
		t.Fatalf("ExitStatus = %q", got)
	}
	// Context cancellation stops a long-running provider.
	sleepCodex := writeExecutable(t, dir, "codex", "#!/bin/sh\nsleep 30\n")
	ctx, cancel := context.WithCancel(t.Context())
	proc, err = StartProcess(ctx, CommandSpec{Runtime: "codex", Command: sleepCodex, CWD: dir})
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
	case <-time.After(3 * time.Second):
		t.Fatal("process did not stop after cancellation")
	}
}

func contains(values []string, want string) bool {
	return slices.Contains(values, want)
}

func readAll(r interface{ Read([]byte) (int, error) }) ([]byte, error) {
	return io.ReadAll(r)
}

func resolveDir(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return dir
	}
	return resolved
}

func TestAgyProcessLifecycle(t *testing.T) {
	dir := t.TempDir()
	agy := writeExecutable(t, dir, "agy", "#!/bin/sh\nprintf '%s\\n' '{\"type\":\"message\",\"result\":\"OK\"}'\nprintf '%s\\n' 'agy diagnostic' >&2\n")
	t.Setenv("PATH", dir)
	proc, err := StartProcess(t.Context(), CommandSpec{Runtime: "antigravity", Command: agy, Args: []string{"--output-format", "stream-json"}, CWD: dir})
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
	if err := voyage.Relay(t.Context(), "agy", dir, "agy-session", strings.NewReader(string(out)), &transcript); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(transcript.String(), `"sessionId":"agy-session"`) {
		t.Fatalf("transcript=%s", transcript.String())
	}
}
