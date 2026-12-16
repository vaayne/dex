package cliproc

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/cliproc/oarbin"
)

func TestUserKeepsInstalledOrExplicitOAR(t *testing.T) {
	t.Parallel()

	// Given an OAR executable on the host PATH.
	bin := t.TempDir()
	installed := filepath.Join(bin, "oar")
	if err := os.Symlink("/bin/sh", installed); err != nil {
		t.Fatal(err)
	}

	// When the user selects the default command, use the installed executable.
	if program, _, err := ResolveProgram(t.Context(), "oar", []string{bin}, os.LookupEnv); err != nil || program != installed {
		t.Fatalf("installed OAR resolved to %q, %v", program, err)
	}

	// When the user selects a missing absolute path, report the missing file.
	missing := filepath.Join(t.TempDir(), "oar")
	if _, _, err := ResolveProgram(t.Context(), missing, []string{bin}, os.LookupEnv); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing explicit OAR path: %v", err)
	}
}

func TestUserRunsDefaultOARWithoutInstallingIt(t *testing.T) {
	if len(oarbin.Bundle) == 0 {
		t.Skip("plain Go build has no generated OAR executable")
	}

	// Given a host PATH with no executables.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	// When the user runs the default OAR command.
	program, env, err := ResolveProgram(t.Context(), "oar", nil, os.LookupEnv)
	if err != nil {
		t.Fatalf("resolve default OAR with an empty PATH: %v", err)
	}
	// The first launch under Rosetta can take longer while it translates OAR.
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	p, err := Start(ctx, Spec{Program: program, Args: []string{"--version"}, Cwd: t.TempDir(), Env: env})
	if err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(p.Stdout)
	p.Stop(true)

	// Then the bundled OAR reports its version and remains available.
	if err != nil || p.ExitCode() != 0 || !strings.Contains(string(output), "0.155.1") {
		t.Fatalf("OAR version = %q, exit %d, stderr %q, read error %v, context error %v", output, p.ExitCode(), p.Stderr(), err, ctx.Err())
	}
	first, err := os.Stat(program)
	if err != nil {
		t.Fatal(err)
	}
	next, _, err := ResolveProgram(t.Context(), "oar", nil, os.LookupEnv)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := os.Stat(next); err != nil || !os.SameFile(first, second) {
		t.Fatalf("second launch did not reuse cached executable: %q, %v", next, err)
	}
}
