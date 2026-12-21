package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/testutil/fakecodex"
)

func TestUserDiscoversAndSetsUpCodex(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	bin, state := writeFakeCodex(t, nil)
	consent := filepath.Join(state, "consent")
	behavior, err := json.Marshal(fakecodex.Behavior{LoginWaitFile: consent})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "behavior.json"), behavior, 0o600); err != nil {
		t.Fatal(err)
	}
	catalog := &Catalog{hostEnv: newToolEnv(home, map[string]string{"PATH": bin, "HOME": home}, nil)}
	const runnerID = "local"

	runtimes, err := catalog.OARRuntimes(t.Context(), runnerID)
	if err != nil {
		t.Fatal(err)
	}
	want := OARRuntime{ID: "codex", Installation: "available", Version: "0.179.0", Command: filepath.Join(bin, "codex"), Status: "logged_in"}
	codexIndex := slices.IndexFunc(runtimes, func(runtime OARRuntime) bool { return runtime.ID == "codex" })
	if codexIndex < 0 || runtimes[codexIndex] != want || len(runtimes) != 2 ||
		runtimes[1-codexIndex] != (OARRuntime{ID: "antigravity", Installation: "not_found", Status: "unknown"}) {
		t.Fatalf("runtimes = %+v, want codex=%+v and missing Antigravity", runtimes, want)
	}

	// Installing when Codex is already present is a no-op.
	var events []OAREvent
	emit := func(event OAREvent) error {
		events = append(events, event)
		return nil
	}
	if err := catalog.SetupOAR(t.Context(), runnerID, "install", "codex", "", emit); err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("install events = %+v", events)
	}

	// Sign in emits the device code and finishes after the user consents.
	if err := catalog.SetupOAR(t.Context(), runnerID, "login", "codex", "", func(event OAREvent) error {
		events = append(events, event)
		if event.Kind == "device_code" {
			return os.WriteFile(consent, nil, 0o600)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(events, []OAREvent{{Kind: "device_code", URL: "https://example.test/device", Code: "A1-B2"}}) {
		t.Fatalf("login events = %+v", events)
	}

	// Unsupported device-code sign-in hands off to the terminal.
	unsupportedBin, unsupportedState := writeFakeCodex(t, &fakecodex.Behavior{LoginMode: "unsupported"})
	unsupported := &Catalog{hostEnv: newToolEnv(home, map[string]string{"PATH": unsupportedBin, "HOME": home}, nil)}
	events = nil
	if err := unsupported.SetupOAR(t.Context(), runnerID, "login", "codex", "", emit); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(events, []OAREvent{{Kind: "manual"}}) {
		t.Fatalf("unsupported login events = %+v", events)
	}
	_ = unsupportedState

	// Other runtimes and release lines are refused.
	for _, tc := range []struct{ runtime, line string }{{"opencode", ""}, {"pi", ""}, {"--help", ""}, {"codex", "v2"}} {
		if err := catalog.SetupOAR(t.Context(), runnerID, "install", tc.runtime, tc.line, emit); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("setup %q/%q error = %v, want ErrInvalidInput", tc.runtime, tc.line, err)
		}
	}

	// Cancelling after the device code stops the login.
	if err := os.Remove(consent); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err = catalog.SetupOAR(ctx, runnerID, "login", "codex", "", func(OAREvent) error {
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("canceled login error = %v, want context.Canceled", err)
	}

	// A Runner without Codex reports that it is not installed.
	empty := t.TempDir()
	noCodex := &Catalog{hostEnv: newToolEnv(empty, map[string]string{"PATH": empty, "HOME": empty}, nil)}
	runtimes, err = noCodex.OARRuntimes(t.Context(), runnerID)
	if err != nil || len(runtimes) != 2 || runtimes[0].ID != "codex" || runtimes[0].Installation != "not_found" || runtimes[0].Status != "unknown" ||
		runtimes[1].ID != "antigravity" || runtimes[1].Installation != "not_found" || runtimes[1].Status != "unknown" {
		t.Fatalf("missing codex runtimes = %+v, err=%v", runtimes, err)
	}

	// An installer failure reports a safe error without the private output.
	installDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(installDir, "curl"), []byte("#!/bin/sh\necho private-output\necho private-error >&2\nexit 7\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	failing := &Catalog{hostEnv: newToolEnv(empty, map[string]string{"PATH": installDir, "HOME": empty}, nil)}
	if err := failing.SetupOAR(t.Context(), runnerID, "install", "codex", "", emit); err == nil || strings.Contains(err.Error(), "private") {
		t.Errorf("install error = %v, want a safe failure", err)
	}
}
