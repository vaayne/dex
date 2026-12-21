package outbound_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/durable/env"
	"github.com/MichaelKinsy/PiG/durable/env/node"
	"github.com/coder/websocket"
	"github.com/recally-io/dex/internal/runner/outbound"
	"github.com/sourcegraph/jsonrpc2"
)

func TestUserStartsCLIOnAnOutboundMachine(t *testing.T) {
	t.Parallel()
	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	proc := spawnCLI(ctx, t, client, "printf tail; exit 7")
	if got, err := io.ReadAll(proc.Stdout); err != nil || string(got) != "tail" {
		t.Fatalf("stdout = %q, %v", got, err)
	}
	if result, err := proc.Wait(); err != nil || !result.GroupGone || result.ExitCode != 7 {
		t.Fatalf("spawn returned %+v, %v", result, err)
	}
	command, err := exec.LookPath("true")
	if err != nil {
		t.Fatal(err)
	}
	params := outbound.SpawnParams{Command: command, Cwd: t.TempDir()}
	noArgs, err := client.Spawn(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(noArgs.Stdout); err != nil || len(got) != 0 {
		t.Fatalf("Spawn with no arguments: stdout = %q, %v", got, err)
	}
	if result, err := noArgs.Wait(); err != nil || result.ExitCode != 0 {
		t.Fatalf("Spawn with no arguments: %+v, %v", result, err)
	}
	info := client.Info()
	if !info.HasCapability("spawn-once") || info.HasCapability("spawn") {
		t.Fatal("Ready must only advertise single-run spawn")
	}
	if err := client.Call(ctx, "spawn", &params, &outbound.SpawnResult{}); err == nil || ctx.Err() != nil {
		t.Fatalf("legacy spawn: %v", err)
	}
	if (runtime.GOOS == "linux" || runtime.GOOS == "darwin") && info.CLIHostKey == "" {
		t.Fatal("Ready does not report the CLI host key")
	}
}

func TestUserReadsAllCLIOutputWithoutSendingInput(t *testing.T) {
	t.Parallel()
	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	params := makeCLI(t, "if read -r line; then exit 1; fi; cat payload; exit 9")
	// Split a rune at the 32 KiB boundary. Include bytes that are not UTF-8.
	payload := bytes.Repeat([]byte{'a'}, (32<<10)-1)
	payload = append(payload, []byte("你好")...)
	payload = append(payload, bytes.Repeat([]byte{0, 255, 10, 1}, 200_000)...)
	if err := os.WriteFile(filepath.Join(params.Cwd, "payload"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	proc, err := client.Spawn(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(proc.Stdout)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("stdout = %d bytes, %v; want %d matching bytes", len(got), err, len(payload))
	}
	if result, err := proc.Wait(); err != nil || !result.GroupGone || result.ExitCode != 9 {
		t.Fatalf("Wait = %+v, %v", result, err)
	}
}

func TestUserStopsCLIWhenCanceledOrDisconnected(t *testing.T) {
	t.Parallel()
	for _, event := range []string{"cancel", "kill", "disconnect"} {
		t.Run(event, func(t *testing.T) {
			t.Parallel()
			client, served := connect(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			runCtx, stop := context.WithCancel(ctx)
			defer stop()
			proc := spawnCLI(runCtx, t, client, "printf ready; exec /bin/sleep 60")
			if got, err := io.ReadFull(proc.Stdout, make([]byte, len("ready"))); err != nil || got != len("ready") {
				t.Fatalf("CLI did not report ready: %d, %v", got, err)
			}
			read := make(chan error, 1)
			go func() {
				_, err := proc.Stdout.Read(make([]byte, 1))
				read <- err
			}()
			want := context.Canceled
			switch event {
			case "cancel":
				stop()
			case "kill":
				proc.Kill()
			case "disconnect":
				want = outbound.ErrUnknown
				client.Close()
			}
			if err := receive(ctx, t, read); !errors.Is(err, want) {
				t.Fatalf("read returned %v; want %v", err, want)
			}
			if _, err := proc.Wait(); !errors.Is(err, want) {
				t.Fatalf("Wait returned %v; want %v", err, want)
			}
			if event == "disconnect" {
				receive(ctx, t, served)
			}
			assertGroupGone(t, proc.Pgid)
		})
	}
}

func TestUserGetsAnErrorWhenCLIOutputQueueFillsWithoutAReader(t *testing.T) {
	t.Parallel()
	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	proc := spawnCLI(ctx, t, client, "exec /bin/dd if=/dev/zero bs=32768 count=256")
	if _, err := proc.Wait(); err == nil || !strings.Contains(err.Error(), "output consumer could not keep up") {
		t.Fatalf("Wait returned %v", err)
	}
	if n, err := proc.Stdout.Read(make([]byte, 1)); n != 0 || err == nil || !strings.Contains(err.Error(), "output consumer could not keep up") {
		t.Fatalf("stdout read after overflow = %d, %v", n, err)
	}
	assertGroupGone(t, proc.Pgid)
	assertRunnerWorks(ctx, t, client)
}

func TestUserCannotStartCLIWithAPreviousGroupStillRunning(t *testing.T) {
	t.Parallel()
	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	old := exec.CommandContext(ctx, "/bin/sleep", "60")
	old.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := old.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Process.Kill(); _ = old.Wait() })

	params := makeCLI(t, "printf started > started")
	params.BlockGroup = old.Process.Pid
	proc, err := client.Spawn(ctx, params)
	if failure, ok := errors.AsType[*env.FileError](err); proc != nil || !ok || string(failure.Code) != outbound.CodeProcessRunning {
		t.Fatalf("Spawn returned %v, %v", proc, err)
	}
	if _, err := os.Stat(filepath.Join(params.Cwd, "started")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("new CLI ran or marker is not accessible: %v", err)
	}
	if err := syscall.Kill(-old.Process.Pid, 0); err != nil {
		t.Fatalf("previous group is no longer alive: %v", err)
	}
}

func TestUserSeesThatAnOldAgentDoesNotSupportSpawn(t *testing.T) {
	t.Parallel()
	client, _ := connectWith(t, func(ctx context.Context, socket *websocket.Conn, _ string) {
		conn := jsonrpc2.NewConn(ctx, outbound.NewStream(ctx, socket), nil)
		defer conn.Close()
		if err := conn.Notify(ctx, outbound.MethodReady, outbound.Ready{OS: runtime.GOOS, Capabilities: []string{"spawn", "spawn-args", "spawn-term"}}); err != nil {
			t.Error(err)
		}
		<-conn.DisconnectNotify()
	})
	if info := client.Info(); info.OS != runtime.GOOS || info.HasCapability(outbound.MethodSpawn) || info.CLIHostKey != "" {
		t.Fatalf("old Ready = %+v", info)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := client.Spawn(ctx, makeCLI(t, "exit 0")); err == nil || !strings.Contains(err.Error(), "update dex-agent") {
		t.Fatalf("old agent: %v", err)
	}
}

func TestUserStartsCLIWithTheRunnerLoginPathAndFilteredEnvironment(t *testing.T) {
	t.Setenv("DEX_TEST_PRIVATE", "private")
	params := makeCLI(t, `printf '%s\n' "$0" "$HOME" "$PATH" "${DEX_TEST_PRIVATE-unset}"; /bin/pwd -P`)
	cliDir := params.Cwd
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(cliDir, "cli"), filepath.Join(work, "cli")); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "work-alias")
	if err := os.Symlink(work, alias); err != nil {
		t.Fatal(err)
	}
	loginPath := strings.Join([]string{"relative", work, alias, cliDir}, string(os.PathListSeparator))
	client, _ := connectWith(t, func(ctx context.Context, socket *websocket.Conn, dir string) {
		_ = outbound.ServeWithInfo(ctx, socket, node.NewNodeExecutionEnv(node.NodeExecutionEnvOptions{Cwd: dir}), outbound.Ready{}, loginPath)
	})
	if info := client.Info(); !info.HasCapability(outbound.MethodSpawn) || info.CLIHostKey != "" {
		t.Fatalf("Ready without a host key = %+v", info)
	}
	params.Command, params.Cwd = filepath.Base(params.Command), alias
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	proc, err := client.Spawn(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(proc.Stdout)
	want := strings.Join([]string{"cli", client.Info().Home, cliDir, "unset", work, ""}, "\n")
	if err != nil || string(got) != want {
		t.Fatalf("CLI reported %q, %v; want %q", got, err, want)
	}
	// Wait for the call to finish, so its trace log cannot reach the next test.
	if _, err := proc.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestUserStartsGoOARCodexOnAnOutboundMachine(t *testing.T) {
	t.Parallel()
	scripts := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "codex.log")
	oarPath := filepath.Join(scripts, "oar")
	oarScript := `#!/bin/sh
if [ "$1" = run ]; then echo node-run >> "` + logPath + `.oar"; exit 1; fi
echo '[]'
`
	if err := os.WriteFile(oarPath, []byte(oarScript), 0o700); err != nil {
		t.Fatal(err)
	}
	codexScript := `#!/bin/sh
log="` + logPath + `"
printf 'codex-args:%s\n' "$*" >> "$log"
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) echo '{"id":1,"result":{}}';;
    *'"method":"thread/start"'*)
      printf 'thread/start:%s\n' "$line" >> "$log"
      echo '{"id":2,"result":{"thread":{"id":"thread-go-1"}}}';;
    *'"method":"turn/start"'*)
      printf 'turn/start:%s\n' "$line" >> "$log"
      echo '{"id":3,"result":{"turn":{"id":"turn-1"}}}'
      printf '%s\n' '{"method":"turn/started","params":{"threadId":"thread-go-1","turn":{"id":"turn-1"}}}'
      printf '%s\n' '{"method":"item/agentMessage/delta","params":{"threadId":"thread-go-1","turnId":"turn-1","itemId":"m1","delta":"gocodex reply"}}'
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"thread-go-1","turn":{"id":"turn-1","status":"completed"}}}';;
  esac
done
`
	if err := os.WriteFile(filepath.Join(scripts, "codex"), []byte(codexScript), 0o700); err != nil {
		t.Fatal(err)
	}
	client, _ := connectWith(t, func(ctx context.Context, socket *websocket.Conn, work string) {
		_ = outbound.ServeWithInfo(ctx, socket, node.NewNodeExecutionEnv(node.NodeExecutionEnvOptions{Cwd: work}), outbound.Ready{CLIHostKey: "relay-host"}, scripts)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	proc, err := client.Spawn(ctx, outbound.SpawnParams{Command: oarPath, Cwd: t.TempDir(), Args: []string{"run", "--json", "--", "codex", "hello"}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(proc.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	result, err := proc.Wait()
	if err != nil || !result.GroupGone || result.ExitCode != 0 {
		t.Fatalf("Wait = %+v, %v; output=%s", result, err, out)
	}
	if !strings.Contains(string(out), `"kind":"frame"`) || !strings.Contains(string(out), "gocodex reply") || !strings.Contains(string(out), `"outcome":{"kind":"completed"}`) {
		t.Fatalf("OAR output = %s", out)
	}
	if _, err := os.Stat(logPath + ".oar"); !os.IsNotExist(err) {
		t.Fatal("Node OAR run stub was executed on the Runner")
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `codex-args:app-server -c sandbox_mode="danger-full-access" --listen stdio://`) {
		t.Fatalf("codex app-server args = %s", data)
	}
}

func makeCLI(t *testing.T, shell string) outbound.SpawnParams {
	t.Helper()
	dir := t.TempDir()
	cli := filepath.Join(dir, "test-cli")
	if err := os.Symlink("/bin/sh", cli); err != nil {
		t.Fatal(err)
	}
	// Pass the CLI argument as a script name. Parallel forks can hold
	// a new executable open for writing and cause ETXTBSY.
	if err := os.WriteFile(filepath.Join(dir, "cli"), []byte(shell+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return outbound.SpawnParams{Command: cli, Cwd: dir, Args: []string{"cli"}}
}

func spawnCLI(ctx context.Context, t *testing.T, client *outbound.Client, shell string) *outbound.Process {
	t.Helper()
	proc, err := client.Spawn(ctx, makeCLI(t, shell))
	if err != nil {
		t.Fatal(err)
	}
	return proc
}

func assertGroupGone(t *testing.T, pgid int) {
	t.Helper()
	if pgid <= 0 {
		t.Fatalf("invalid PGID %d", pgid)
	}
	if err := syscall.Kill(-pgid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("process group %d still exists: %v", pgid, err)
	}
}

func assertRunnerWorks(ctx context.Context, t *testing.T, client *outbound.Client) {
	t.Helper()
	if code, err := client.Exec(ctx, "exit 3", outbound.ExecParams{}, nil); err != nil || code != 3 {
		t.Fatalf("next exec returned %d, %v", code, err)
	}
}

func TestUserStopsRunnerCLIAfterOutputEOF(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, script string
		code         int
	}{
		{"trap", "trap 'exit 9' TERM; printf ready; exec 1>&-; while :; do sleep 0.1; done", 9},
		{"ignore", "trap '' TERM; printf ready; exec 1>&-; exec /bin/sleep 60", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client, _ := connect(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			params := makeCLI(t, "printf '%09000dend' 1 >&2; "+tc.script)
			p, err := client.Spawn(ctx, params)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(p.Stdout, make([]byte, 5)); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			r, err := p.Wait()
			if err != nil || !r.GroupGone || r.ExitCode != tc.code || tc.code < 0 && time.Since(start) < 5*time.Second {
				t.Fatalf("exit %d after %v: %v", r.ExitCode, time.Since(start), err)
			}
			if len(r.Stderr) != 8192 || !strings.HasSuffix(r.Stderr, "1end") {
				t.Fatalf("unexpected stderr tail (%d bytes)", len(r.Stderr))
			}
		})
	}
}
