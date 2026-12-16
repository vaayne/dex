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
	if proc, err := client.Spawn(ctx, params); proc != nil || err == nil || !strings.Contains(err.Error(), "update the Dex server") {
		t.Fatalf("Spawn without arguments set: %v, %v", proc, err)
	}
	params.Args = []string{}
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
	if !info.HasCapability(outbound.MethodSpawn) || !info.HasCapability(outbound.CapabilitySpawnArgs) {
		t.Fatal("Ready does not advertise spawn")
	}
	if (runtime.GOOS == "linux" || runtime.GOOS == "darwin") && info.CLIHostKey == "" {
		t.Fatal("Ready does not report the CLI host key")
	}
}

func TestUserClosingCLIOutputLetsTheCLISeeInputEOF(t *testing.T) {
	t.Parallel()
	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	proc := spawnCLI(ctx, t, client, "printf tail; exec 1>&-; if ! read -r line; then exit 9; fi; exit 1")
	if got, err := io.ReadAll(proc.Stdout); err != nil || string(got) != "tail" {
		t.Fatalf("stdout = %q, %v", got, err)
	}
	if result, err := proc.Wait(); err != nil || !result.GroupGone || result.ExitCode != 9 {
		t.Fatalf("Wait = %+v, %v; CLI did not see stdin EOF", result, err)
	}
}

func TestUserStreamsCLIBytesAndClosesInput(t *testing.T) {
	t.Parallel()
	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	proc := spawnCLI(ctx, t, client, "printf ignored >&2; /bin/cat; printf 'at EOF'; exit 9")
	// Split a rune at the 32 KiB boundary. Include bytes that are not UTF-8.
	payload := bytes.Repeat([]byte{'a'}, (32<<10)-1)
	payload = append(payload, []byte("你好")...)
	payload = append(payload, bytes.Repeat([]byte{0, 255, 10, 1}, 200_000)...)

	type readResult struct {
		data []byte
		err  error
	}
	read := make(chan readResult, 1)
	go func() {
		data, err := io.ReadAll(proc.Stdout)
		read <- readResult{data, err}
	}()
	if n, err := proc.Stdin.Write(payload); err != nil || n != len(payload) {
		t.Fatalf("write = %d, %v; want %d bytes", n, err, len(payload))
	}
	if err := proc.Stdin.Close(); err != nil {
		t.Fatal(err)
	}
	got := receive(ctx, t, read)
	payload = append(payload, "at EOF"...)
	if got.err != nil || !bytes.Equal(got.data, payload) {
		t.Fatalf("stdout = %d bytes, %v; want %d matching bytes", len(got.data), got.err, len(payload))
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

func TestUserGetsAnErrorWhenCLIInputQueueFills(t *testing.T) {
	t.Parallel()
	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	proc := spawnCLI(ctx, t, client, "exec /bin/sleep 60")
	_, _ = proc.Stdin.Write(make([]byte, 4<<20))
	if _, err := proc.Wait(); err == nil || !strings.Contains(err.Error(), "input queue is full") {
		t.Fatalf("Wait returned %v", err)
	}
	assertGroupGone(t, proc.Pgid)
	assertRunnerWorks(ctx, t, client)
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
		if err := conn.Notify(ctx, outbound.MethodReady, struct {
			OS string `json:"os"`
		}{runtime.GOOS}); err != nil {
			t.Error(err)
		}
		<-conn.DisconnectNotify()
	})
	if info := client.Info(); info.OS != runtime.GOOS || info.HasCapability(outbound.MethodSpawn) || info.CLIHostKey != "" {
		t.Fatalf("old Ready = %+v", info)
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

func TestUserStopsGracefulRunnerCLI(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, script string
		code         int
	}{
		{"trap", "trap 'exit 9' TERM; printf ready; read -r line", 9},
		{"ignore", "trap '' TERM; printf ready; exec /bin/sleep 60", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client, _ := connect(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			params := makeCLI(t, "printf '%09000dend' 1 >&2; "+tc.script)
			params.GracefulTerm, params.CaptureStderr = true, true
			p, err := client.Spawn(ctx, params)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(p.Stdout, make([]byte, 5)); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			if err := p.Stdin.Close(); err != nil {
				t.Fatal(err)
			}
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
