package acpproc

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestUserFindsInstalledACPCLIs(t *testing.T) {
	t.Parallel()
	// Given a login PATH with runnable CLIs and a non-executable file.
	bin := t.TempDir()
	agy := filepath.Join(bin, "agy")
	claude := filepath.Join(bin, "claude-code-acp")
	for _, program := range []string{agy, claude} {
		if err := os.WriteFile(program, []byte("#!/bin/sh\n: > \"$0-ran\"\nexit 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "gemini"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// When Dex checks the PATH, then runnable files come first without starting them.
	got := DetectCLIs(ExecutablePath(bin, ""))
	want := []CLI{
		{ID: "agy", Name: "Antigravity", Command: "agy", Args: "acp --disable-telemetry --cli_log_file " + os.DevNull, Path: agy, Detected: true},
		{ID: "claude-code", Name: "Claude Code", Command: "claude-code-acp", Path: claude, Detected: true},
		{ID: "codex", Name: "Codex", Command: "codex-acp"},
		{ID: "gemini", Name: "Gemini CLI", Command: "gemini", Args: "--acp"},
		{ID: "opencode-acp", Name: "OpenCode", Command: "opencode", Args: "acp"},
	}
	if len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Fatalf("CLIs = %+v; want %+v", got, want)
	}
	for _, program := range []string{agy, claude} {
		if _, err := os.Stat(program + "-ran"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("detection must not run %s: %v", program, err)
		}
	}
}
