package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestUserDiscoversAndSetsUpOARRuntimes(t *testing.T) {
	t.Parallel()

	// Given an OAR CLI that exposes installation, account, and setup reports.
	path := t.TempDir()
	script := `#!/bin/sh
set -eu
case "$*" in
"installation --json")
  echo '[{"runtimeId":"codex","installation":{"kind":"available","version":"1.0","command":"/bin/codex"}},{"runtimeId":"opencode","installation":{"kind":"not_found"}},{"runtimeId":"claude","error":"private-error"}]'
  exit 1;;
"account status --json")
  echo '[{"runtimeId":"codex","status":{"kind":"logged_out"}},{"runtimeId":"claude","error":"private-error"}]'
  exit 1;;
"install opencode --line v2 --json")
  echo '{"runtimeId":"opencode","install":{"kind":"installed"}}';;
"install codex --json")
  echo '{"runtimeId":"codex","install":{"kind":"failed","output":"private-output"}}'
  echo private-stderr >&2;;
"account login codex --json")
  echo '{"event":{"kind":"info","message":"private-info"}}'
  echo '{"event":{"kind":"auth_url","url":"javascript:private-url"}}'
  echo '{"event":{"kind":"auth_url","url":"https://example.test/authorize"}}'
  echo '{"event":{"kind":"device_code","verificationUri":"https://example.test/device","userCode":"A1-B2"}}'
  echo '{"result":{"runtimeId":"codex","result":{"kind":"logged_in","account":{"email":"private-email"}}}}';;
"account login claude --json")
  trap 'printf cleaned > "$0.cleaned"; exit 130' INT
  echo '{"prompt":{"kind":"secret","message":"private-prompt"}}'
  while :; do :; done;;
*) exit 7;;
esac
`
	if err := os.WriteFile(filepath.Join(path, "oar"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	catalog := &Catalog{hostEnv: newToolEnv(path, map[string]string{"PATH": path}, nil)}
	const runnerID = "local"
	// When the user checks what is available on the selected host.
	runtimes, err := catalog.OARRuntimes(t.Context(), runnerID)
	if err != nil {
		t.Fatal(err)
	}

	// Then a failing runtime does not hide the status of the other runtimes.
	for _, want := range []OARRuntime{
		{ID: "codex", Installation: "available", Version: "1.0", Command: "/bin/codex", Status: "logged_out"},
		{ID: "opencode", Installation: "not_found", Status: "unknown"},
		{ID: "claude", Installation: "unknown", Status: "unknown"},
	} {
		if !slices.Contains(runtimes, want) {
			t.Errorf("runtimes = %+v, missing %+v", runtimes, want)
		}
	}

	// When the user installs an OpenCode release line and signs in to Codex.
	var events []OAREvent
	emit := func(event OAREvent) error {
		events = append(events, event)
		return nil
	}
	if err := catalog.SetupOAR(t.Context(), runnerID, "install", "opencode", "v2", emit); err != nil {
		t.Fatal(err)
	}
	if err := catalog.SetupOAR(t.Context(), runnerID, "login", "codex", "", emit); err != nil {
		t.Fatal(err)
	}

	// Then the user only sees browser actions the UI can safely present.
	want := []OAREvent{
		{Kind: "auth_url", URL: "https://example.test/authorize"},
		{Kind: "device_code", URL: "https://example.test/device", Code: "A1-B2"},
	}
	if !slices.Equal(events, want) {
		t.Errorf("login events = %+v, want %+v", events, want)
	}
	events = nil
	if err := catalog.SetupOAR(t.Context(), runnerID, "login", "claude", "", emit); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(events, []OAREvent{{Kind: "manual"}}) {
		t.Errorf("prompt events = %+v, want manual handoff", events)
	}
	if _, err := os.Stat(filepath.Join(path, "oar.cleaned")); err != nil {
		t.Errorf("OAR did not receive a login interrupt: %v", err)
	}
	if err := catalog.SetupOAR(t.Context(), runnerID, "install", "codex", "", emit); err == nil || strings.Contains(err.Error(), "private-") {
		t.Errorf("install error = %v, want a safe failure", err)
	}
	if err := catalog.SetupOAR(t.Context(), runnerID, "install", "--help", "", emit); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("invalid runtime error = %v, want ErrInvalidInput", err)
	}

	// When the user cancels after receiving a login URL, then setup returns.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err = catalog.SetupOAR(ctx, runnerID, "login", "codex", "", func(OAREvent) error {
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("canceled login error = %v, want context.Canceled", err)
	}

	// A Runner without OAR yields a distinct error the caller can act on.
	emptyPath := t.TempDir()
	noOAR := &Catalog{hostEnv: newToolEnv(emptyPath, map[string]string{"PATH": emptyPath}, nil)}
	if _, err := noOAR.OARRuntimes(t.Context(), runnerID); !errors.Is(err, ErrOARNotFound) {
		t.Errorf("error = %v, want ErrOARNotFound", err)
	}
}
