package acpproc

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestUserKeepsExistingACPHostBindings(t *testing.T) {
	t.Parallel()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "home-alias")
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	id := machineID()
	if id == "" {
		t.Skip("machine ID unavailable")
	}
	want := fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%d\x00%s", runtime.GOOS, id, os.Getuid(), home)))
	if got, err := HostKey(alias); err != nil || got != want {
		t.Fatalf("HostKey = %q, %v; want %q", got, err, want)
	}
	if _, err := HostKey(filepath.Join(home, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("HostKey for missing home returned %v", err)
	}
}

func TestUserResolvesOnlyAllowedACPExecutablePaths(t *testing.T) {
	t.Parallel()
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	alias := filepath.Join(t.TempDir(), "cwd-alias")
	if err := os.Symlink(cwd, alias); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{cwd, bin} {
		if err := os.WriteFile(filepath.Join(dir, "gemini"), []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	dirs := ExecutablePath(strings.Join([]string{".", "", cwd, alias, bin}, string(os.PathListSeparator)), cwd)
	if !slices.Equal(dirs, []string{bin}) {
		t.Fatalf("PATH = %v", dirs)
	}
	program, err := FindProgram("gemini", dirs)
	if err != nil || program != filepath.Join(bin, "gemini") || !slices.Equal(Args(program, ""), []string{"--acp"}) {
		t.Fatalf("FindProgram = %q, %v; args = %v", program, err, Args(program, ""))
	}
	if _, err := FindProgram("./gemini", dirs); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("FindProgram for relative path returned %v", err)
	}
}
