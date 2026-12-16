package cliproc_test

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/cliproc"
)

func TestUserRunsDefaultOARWithoutInstallingIt(t *testing.T) {
	// Given a host PATH with Node and no OAR executable.
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node is required to exercise the bundled OAR")
	}
	dir := t.TempDir()
	if err := os.Symlink(node, filepath.Join(dir, "node")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}

	// When the user runs the default OAR command.
	spec, err := cliproc.ResolveProgram(ctx, "oar", []string{dir}, func(key string) (string, bool) {
		return home, key == "HOME"
	})
	if err != nil {
		t.Fatalf("resolve default OAR with only Node on PATH: %v", err)
	}
	spec.Args, spec.Cwd = []string{"--version"}, t.TempDir()
	p, err := cliproc.Start(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(p.Stdout)
	p.Stop(true)

	// Then the bundled OAR reports its version.
	if err != nil || p.ExitCode() != 0 || !strings.Contains(string(output), "0.155.1") {
		t.Fatalf("OAR version = %q, exit %d, stderr %q, read error %v", output, p.ExitCode(), p.Stderr(), err)
	}
	if entries, err := os.ReadDir(cache); err != nil || len(entries) != 0 {
		t.Fatalf("cache directory after OAR exit = %v, %v", entries, err)
	}

	// If OAR cannot start, the launch directory is also removed.
	spec.Cwd = filepath.Join(spec.Cwd, "missing")
	if p, err := cliproc.Start(ctx, spec); err == nil {
		p.Stop(false)
		t.Fatal("OAR started with a missing working directory")
	}
	if entries, err := os.ReadDir(cache); err != nil || len(entries) != 0 {
		t.Fatalf("cache directory after OAR start failure = %v, %v", entries, err)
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
			p, err := cliproc.Start(ctx, cliproc.Spec{Program: "/bin/sh", Args: []string{"-c", "printf '%09000dend' 1 >&2; " + tc.script}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(p.Stdout, make([]byte, 5)); err != nil {
				p.Stop(false)
				t.Fatal(err)
			}
			start := time.Now()
			cancel()
			if !p.Stop(false) || p.ExitCode() != tc.code || tc.code < 0 && time.Since(start) < 5*time.Second {
				t.Fatalf("exit %d after %v", p.ExitCode(), time.Since(start))
			}
			if got := p.Stderr(); len(got) != 8192 || !strings.HasSuffix(got, "1end") {
				t.Fatalf("unexpected stderr tail (%d bytes)", len(got))
			}
		})
	}
}
