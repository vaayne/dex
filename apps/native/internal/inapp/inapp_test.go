package inapp_test

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/recally-io/dex/apps/native/internal/inapp"
)

func TestUserFindsLoginShellCLIsOnlyInDesktopLocalWorkspace(t *testing.T) {
	// The fixture shell adds a CLI that is absent from the app process PATH.
	dir := t.TempDir()
	cli := filepath.Join(dir, "codex-acp")
	shell := filepath.Join(dir, "shell")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nexport PATH=\"${SHELL%/*}\"\nexec /bin/sh -c \"$4\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", shell)

	for _, mobile := range []bool{false, true} {
		instance, err := inapp.Start(t.Context(), inapp.Config{DataDir: t.TempDir(), Mobile: mobile})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := instance.Close(); err != nil {
				t.Error(err)
			}
		})
		w := httptest.NewRecorder()
		instance.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/settings", nil))
		type localCLI struct {
			ID   string `json:"id"`
			Path string `json:"path"`
		}
		var settings struct {
			LocalCLIs []localCLI `json:"localClis"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &settings); err != nil || w.Code != http.StatusOK {
			t.Fatalf("mobile=%t: GET /api/settings: status %d, error %v", mobile, w.Code, err)
		}
		want := cli
		if mobile {
			want = ""
		}
		if !slices.ContainsFunc(settings.LocalCLIs, func(entry localCLI) bool {
			return entry.ID == "codex" && entry.Path == want
		}) {
			t.Errorf("mobile=%t: want Codex path %q in %+v", mobile, want, settings.LocalCLIs)
		}
	}
}

func TestUserOpensLocalWorkspaceWithoutAServer(t *testing.T) {
	t.Parallel()
	// Given an isolated data directory, start the runtime without a listener.
	cfg := inapp.Config{DataDir: t.TempDir(), Version: "local-test", Mobile: true}
	instance, err := inapp.Start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})

	if other, err := inapp.Start(t.Context(), cfg); err == nil {
		_ = other.Close()
		t.Fatal("a second runtime opened the same workspace")
	}

	// When the caller requests health and the workspace, both are available without sign-in.
	for _, check := range []struct{ path, contentType, body string }{
		{"/api/health", "application/json", "local-test"},
		{"/", "text/html", `id="root"`},
	} {
		w := httptest.NewRecorder()
		instance.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, check.path, nil))
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), check.contentType) || !strings.Contains(w.Body.String(), check.body) {
			t.Errorf("GET %s: status %d, type %q, want %q in body", check.path, w.Code, w.Header().Get("Content-Type"), check.body)
		}
	}

	// A caller outside the native bridge cannot bypass cross-origin protection.
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/tasks", nil)
	request.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	instance.Handler().ServeHTTP(w, request)
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-site POST: status %d, want %d", w.Code, http.StatusForbidden)
	}
}
