//go:build !windows

package ssh_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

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
for arg do
 if [ "$arg" = StrictHostKeyChecking=yes ]; then strict=yes; fi
done
[ "$strict" = yes ] || exit 1
exec sh -c "$arg"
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
}
