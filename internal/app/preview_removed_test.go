package app_test

import (
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/host/service"
)

func TestUserKeepsAuthenticatedChatWithoutServicePreview(t *testing.T) {
	t.Parallel()

	// Given a workspace with a persisted Owner authentication requirement.
	dataDir := t.TempDir()
	conn, err := db.Open(t.Context(), filepath.Join(dataDir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), `UPDATE system_settings SET require_owner_auth = 1 WHERE id = 1`); err != nil {
		_ = conn.Close()
		t.Fatalf("require workspace authentication: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	// Dex refuses unauthenticated starts even when the previous start also failed.
	requireAuth := func() {
		t.Helper()
		a, err := app.Start(t.Context(), app.Config{DataDir: dataDir, FakeModel: true})
		if a != nil {
			_ = a.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "this workspace requires owner authentication") {
			t.Fatalf("app.Start without token error = %v, want workspace authentication refusal", err)
		}
	}
	requireAuth()
	requireAuth()

	// When Dex starts with token authentication enabled, the existing token flow works.
	d := startDexWith(t, app.Config{DataDir: dataDir, RequireToken: true})
	token, err := service.StoredToken(t.Context(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	d.srv.Client().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		cloned := req.Clone(req.Context())
		cloned.Header.Set("Authorization", "Bearer "+token)
		return http.DefaultTransport.RoundTrip(cloned)
	})

	// Then the removed preview settings API is no longer served.
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		req, err := http.NewRequestWithContext(t.Context(), method, d.srv.URL+"/api/settings/preview", strings.NewReader(`{"domain":"preview.example.test"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s /api/settings/preview status = %d, want 404 or 405", method, resp.StatusCode)
		}
	}

	// And an unauthenticated request arriving with a legacy wildcard preview Host cannot bypass token auth.
	legacyReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, d.srv.URL+"/api/bots", nil)
	if err != nil {
		t.Fatal(err)
	}
	legacyReq.Host = "abc.preview.example.test"
	legacyResp, err := http.DefaultClient.Do(legacyReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = legacyResp.Body.Close()
	if legacyResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated legacy preview host /api/bots status = %d, want 401", legacyResp.StatusCode)
	}

	// And normal authenticated Owner chat continues to work.
	d.setModel(t, "echo")
	chatID := d.newSessionWithMessage(t, "upgrade-ok")
	d.watch(t, chatID).until(t, "echo reply", answeredWith("upgrade-ok"))

	// And the removed expose tool is not registered in the Bot toolset.
	d.setModel(t, "tool-names")
	toolNamesChatID := d.newSessionWithMessage(t, "list tools")
	d.watch(t, toolNamesChatID).until(t, "tool names without expose", func(tr *transcript) bool {
		n := len(tr.items)
		if tr.running || n == 0 || tr.items[n-1].Kind != "assistant" {
			return false
		}
		names := strings.Split(strings.TrimSpace(tr.items[n-1].Text), ",")
		if !slices.Contains(names, "tool_search") {
			t.Errorf("registered tool list is missing tool_search: %v", names)
		}
		if slices.Contains(names, "expose") {
			t.Errorf("expose tool is still registered: %v", names)
		}
		return true
	})

	// And attempting to invoke expose explicitly fails as an unknown/unregistered tool.
	d.setModel(t, "tool")
	toolChatID := d.newSessionWithMessage(t, `expose {"port":5173}`)
	d.watch(t, toolChatID).until(t, "expose tool rejected", func(tr *transcript) bool {
		if tr.running {
			return false
		}
		for _, item := range tr.items {
			if item.Kind == "tool" && item.Name == "expose" {
				if item.Status != "error" || !strings.Contains(item.Output, "Tool expose is not available") {
					t.Errorf("expose call = %q, %q, want tool unavailable", item.Status, item.Output)
				}
				return true
			}
		}
		return false
	})

	d.stop()
	requireAuth()
}

func TestUserCanStartFreshWorkspaceOnLoopbackWithoutToken(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.must(t, http.MethodGet, "/api/bots", nil, nil)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
