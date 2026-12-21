package oar

import (
	"context"
	"errors"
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

func writeFakeCodex(t *testing.T, dir string, logPath string) {
	t.Helper()
	script := `#!/bin/sh
log="` + logPath + `"
printf 'args:%s\n' "$*" >> "$log"
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      echo '{"id":1,"result":{}}'
      ;;
    *'"method":"initialized"'*)
      ;;
    *'"method":"thread/start"'*)
      printf 'thread/start:%s\n' "$line" >> "$log"
      echo '{"id":2,"result":{"thread":{"id":"thread-go-1"}}}'
      ;;
    *'"method":"thread/resume"'*)
      printf 'thread/resume:%s\n' "$line" >> "$log"
      echo '{"id":2,"result":{"thread":{"id":"thread-go-1"}}}'
      ;;
    *'"method":"turn/start"'*)
      printf 'turn/start:%s\n' "$line" >> "$log"
      echo '{"id":3,"result":{"turn":{"id":"turn-1"}}}'
      printf '%s\n' '{"method":"turn/started","params":{"threadId":"thread-go-1","turn":{"id":"turn-1"}}}'
      printf '%s\n' '{"method":"item/agentMessage/delta","params":{"threadId":"thread-go-1","turnId":"turn-1","itemId":"m1","delta":"gocodex reply"}}'
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"thread-go-1","turn":{"id":"turn-1","status":"completed"}}}'
      ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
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

func TestStartCLIRejectsCodexRunWithoutCodex(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "node.log")
	oarPath := writeCLITestExecutable(t, dir, "oar", `#!/bin/sh
echo node-run >> "`+logPath+`"
printf '%s\n' '{"outcome":{"kind":"completed"}}'
`)
	_, err := StartCLI(t.Context(), CLISpec{
		Program: oarPath, Args: []string{"run", "--json", "--", "codex", "hello"},
		CWD: dir, Env: []string{"PATH=" + dir},
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatal("Node OAR program was executed")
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
