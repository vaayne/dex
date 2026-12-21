package oar

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeCLITestExecutable(t *testing.T, dir, name, script string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUserStopsGracefulCLI(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, script string
		code         int
	}{
		{"trap", "trap 'exit 9' TERM; printf ready; while :; do sleep 0.1; done", 9},
		{"ignore", "trap '' TERM; printf ready; exec /bin/sleep 60", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			p, err := StartCLI(ctx, CLISpec{Program: "/bin/sh", Args: []string{"-c", "printf '%09000dend' 1 >&2; " + tc.script}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(p.Stdout, make([]byte, 5)); err != nil {
				p.Stop(false)
				t.Fatal(err)
			}
			start := time.Now()
			cancel()
			result := p.Stop(false)
			if !result.GroupGone || result.ExitCode != tc.code || tc.code < 0 && time.Since(start) < 5*time.Second {
				t.Fatalf("exit %d after %v: %+v", result.ExitCode, time.Since(start), result)
			}
			if len(result.Stderr) != 8192 || !strings.HasSuffix(result.Stderr, "1end") {
				t.Fatalf("unexpected stderr tail (%d bytes)", len(result.Stderr))
			}
		})
	}
}

func TestStartCLIUsesGoCodexForCodexRun(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "codex.log")
	oarPath := writeCLITestExecutable(t, dir, "oar", `#!/bin/sh
echo node-run >> "`+logPath+`.node"
exit 1
`)
	writeFakeCodex(t, dir, logPath)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	proc, err := StartCLI(ctx, CLISpec{
		Program: oarPath, Args: []string{"run", "--json", "--", "codex", "hello"},
		CWD: t.TempDir(), Env: []string{"PATH=" + dir},
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(proc.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	result := proc.Stop(true)
	if !result.GroupGone || result.ExitCode != 0 {
		t.Fatalf("result = %+v; output=%s", result, out)
	}
	if !strings.Contains(string(out), `"kind":"frame"`) || !strings.Contains(string(out), "gocodex reply") || !strings.Contains(string(out), `"outcome":{"kind":"completed"}`) {
		t.Fatalf("output = %s", out)
	}
	if _, err := os.Stat(logPath + ".node"); !os.IsNotExist(err) {
		t.Fatal("Node OAR program was executed")
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `args:app-server -c sandbox_mode="danger-full-access" --listen stdio://`) {
		t.Fatalf("codex log = %s", data)
	}
}

func TestStartCLIFallsBackToConfiguredProgramWithoutCodex(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	oarPath := writeCLITestExecutable(t, dir, "oar", `#!/bin/sh
printf '%s\n' '{"kind":"frame","sessionId":"node-1","body":{"events":[{"kind":"text_delta","text":"node reply"}]}}'
printf '%s\n' '{"outcome":{"kind":"completed"}}'
`)
	proc, err := StartCLI(t.Context(), CLISpec{
		Program: oarPath, Args: []string{"run", "--json", "--", "codex", "hello"},
		CWD: dir, Env: []string{"PATH=" + dir},
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(proc.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	result := proc.Stop(true)
	if !result.GroupGone || result.ExitCode != 0 || !strings.Contains(string(out), "node reply") {
		t.Fatalf("result = %+v output=%s", result, out)
	}
}

func TestStopGoCodexCLIKillsProcessGroup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidPath := filepath.Join(t.TempDir(), "codex.pid")
	oarPath := writeCLITestExecutable(t, dir, "oar", "#!/bin/sh\nexit 1\n")
	writeCLITestExecutable(t, dir, "codex", `#!/bin/sh
echo $$ > "`+pidPath+`"
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) echo '{"id":1,"result":{}}';;
    *'"method":"thread/start"'*) echo '{"id":2,"result":{"thread":{"id":"thread-cancel"}}}';;
    *'"method":"turn/start"'*) echo '{"id":3,"result":{"turn":{"id":"turn-1"}}}'; sleep 60 & wait;;
  esac
done
`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	proc, err := StartCLI(ctx, CLISpec{
		Program: oarPath, Args: []string{"run", "--json", "--", "codex", "wait"},
		CWD: dir, Env: []string{"PATH=" + dir},
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(pidPath); err == nil {
			break
		}
		if time.Now().After(deadline) {
			proc.Stop(false)
			t.Fatal("codex app-server did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !GroupExists(proc.PGID) {
		proc.Stop(false)
		t.Fatalf("process group %d is not running", proc.PGID)
	}
	cancel()
	result := proc.Stop(false)
	if !result.GroupGone || GroupExists(proc.PGID) {
		t.Fatalf("result = %+v; group %d still exists", result, proc.PGID)
	}
}

func TestAgyProcessLifecycle(t *testing.T) {
	dir := t.TempDir()
	agy := writeCLITestExecutable(t, dir, "agy", "#!/bin/sh\nprintf '%s\\n' '{\"type\":\"message\",\"result\":\"OK\"}'\nprintf '%s\\n' 'agy diagnostic' >&2\n")
	t.Setenv("PATH", dir)
	proc, err := StartProcess(t.Context(), CommandSpec{Runtime: "agy", Command: agy, Args: []string{"--output-format", "stream-json"}, CWD: dir})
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
	if err := Relay(t.Context(), "agy", dir, "agy-session", strings.NewReader(string(out)), &transcript); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(transcript.String(), `"sessionId":"agy-session"`) {
		t.Fatalf("transcript=%s", transcript.String())
	}
}
