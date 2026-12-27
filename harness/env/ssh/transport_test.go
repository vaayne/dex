//go:build !windows

package ssh_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/harness/env/remote"
	"github.com/vaayne/dex/harness/env/ssh"
)

func TestSSHUploadAndDaemon(t *testing.T) {
	t.Parallel()
	daemon := os.Getenv("PI_ENV_TEST_DAEMON")
	if daemon == "" {
		t.Skip("PI_ENV_TEST_DAEMON is unset")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	dir := t.TempDir()
	command := filepath.Join(dir, "ssh")
	// Run the remote shell locally after checking the SSH trust policy.
	const script = `#!/bin/sh
TMPDIR=${0%/*}
export TMPDIR
for arg do
 if [ "$arg" = StrictHostKeyChecking=yes ]; then strict=yes; fi
 if [ "$arg" = HostKeyAlias=test ]; then alias_ok=yes; fi
 if [ "$arg" = "UserKnownHostsFile=\"$TMPDIR/known_hosts\"" ]; then known=yes; fi
done
[ "$strict$alias_ok$known" = yesyesyes ] || exit 1
sh -c "$arg" && : > "$TMPDIR/exited"
`
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	target := ssh.Target{Host: "test.invalid", HostKeyAlias: "test", SSH: &command, KnownHostsFile: filepath.Join(dir, "known_hosts")}
	c, err := ssh.OpenDaemon(ctx, target, daemon)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fs, err := remote.NewEnvironment(c, "test", dir)
	if err != nil {
		t.Fatal(err)
	}
	input := []byte{0, 255, 'a'}
	if err := fs.WriteFile(ctx, "blob", input); err != nil {
		t.Fatal(err)
	}
	got, err := fs.ReadBinaryFile(ctx, "blob")
	if err != nil || !bytes.Equal(got, input) {
		t.Fatalf("download: %v %v", got, err)
	}
	// Cancel after the remote process starts, then reuse the same daemon.
	run, stop := context.WithCancel(ctx)
	defer stop()
	_, err = fs.Exec(run, "echo $$ > child.pid; echo started; exec sleep 60", &env.ShellExecOptions{
		OnOutput: func(_ context.Context, text string, _ env.ShellOutputInfo) {
			if strings.Contains(text, "started") {
				stop()
			}
		},
	})
	if failure, ok := errors.AsType[*env.ExecutionError](err); !ok || failure.Code != env.ExecutionErrorAborted || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel remote command: %v", err)
	}
	// Confirm the child exited before the connection closes.
	if result, err := fs.Exec(ctx, `pid=$(cat child.pid) || exit 1; while kill -0 "$pid" 2>/dev/null; do sleep 0.02; done`, &env.ShellExecOptions{Timeout: new(3.0)}); err != nil || result.ExitCode != 0 {
		t.Fatalf("child exit check: %+v, %v", result, err)
	}
	got, err = fs.ReadBinaryFile(ctx, "blob")
	if err != nil || !bytes.Equal(got, input) {
		t.Fatalf("reuse after cancellation: %v %v", got, err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.ReadBinaryFile(ctx, "blob"); !errors.Is(err, io.ErrClosedPipe) && !errors.Is(err, os.ErrClosed) {
		t.Fatalf("read after close: %v", err)
	}
	// Closing the transport sends EOF. Wait for the remote shell's EXIT trap.
	for {
		if _, err := os.Stat(filepath.Join(dir, "exited")); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("SSH fixture did not exit after close")
		case <-time.After(10 * time.Millisecond):
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "pi-ssh-env.") {
			t.Fatal("uploaded daemon still present after close")
		}
	}
}
