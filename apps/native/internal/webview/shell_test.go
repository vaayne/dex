package webview

import (
	"encoding/base64"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/apps/native/internal/bridge"
)

func TestCanonicalOriginBlocksInternalSchemesAndHosts(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{
		"https://shell.dex.internal",
		"https://shell.dex.internal:443",
		"https://local.dex.internal",
		"https://artifact-preview.dex.internal",
		"http://shell.dex.internal",
	} {
		if got, ok := CanonicalOrigin(bad, true); ok {
			t.Errorf("CanonicalOrigin(%q) = %q, want rejected", bad, got)
		}
	}
}

func TestShellHandlerStrictAllowlistAndCSP(t *testing.T) {
	t.Parallel()
	h := ShellHandler()
	for _, tc := range []struct {
		method string
		path   string
		status int
	}{
		{http.MethodGet, "/", http.StatusOK},
		{http.MethodGet, "/shell.html", http.StatusOK},
		{http.MethodHead, "/shell.html", http.StatusOK},
		{http.MethodPost, "/shell.html", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/health", http.StatusNotFound},
		{http.MethodGet, "/b/default", http.StatusNotFound},
		{http.MethodGet, "/index.html", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, rec.Code, tc.status)
		}
		csp := rec.Header().Get("Content-Security-Policy")
		for _, directive := range []string{"connect-src 'none'", "frame-src 'none'", "frame-ancestors 'none'"} {
			if !strings.Contains(csp, directive) {
				t.Errorf("%s %s missing CSP directive %q (got %q)", tc.method, tc.path, directive, csp)
			}
		}
		if tc.method == http.MethodHead && rec.Body.Len() != 0 {
			t.Errorf("HEAD %s returned non-empty body", tc.path)
		}
	}
}

func TestAndroidShellStaticBridgeContract(t *testing.T) {
	t.Parallel()
	b := bridge.New(ShellHandler())
	send := func(raw string) (string, map[string]any) {
		t.Helper()
		type reply struct {
			cmd  string
			body string
		}
		ch := make(chan reply, 1)
		b.HandleMessage(t.Context(), raw, true, func(cmd string, value any) {
			s, _ := value.(string)
			ch <- reply{cmd: cmd, body: s}
		})
		select {
		case got := <-ch:
			var wrapper struct {
				Response map[string]any `json:"response"`
			}
			if err := json.Unmarshal([]byte(got.body), &wrapper); err != nil {
				t.Fatalf("unmarshal staticResult %q: %v", got.body, err)
			}
			return got.cmd, wrapper.Response
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for staticResult")
			return "", nil
		}
	}

	// Mirrors the exact JSON envelope built by ShellView.java localResource().
	htmlReq, err := json.Marshal(map[string]any{
		"op":     "static",
		"id":     "1",
		"method": "GET",
		"url":    "/shell.html",
		"headers": map[string][]string{
			"Accept": {"text/html"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd, resp := send(string(htmlReq))
	if cmd != "staticResult" {
		t.Fatalf("command = %q, want staticResult", cmd)
	}
	if status, _ := resp["status"].(float64); status != http.StatusOK {
		t.Fatalf("shell.html status = %v, want 200", resp["status"])
	}
	encodedBody, _ := resp["body"].(string)
	htmlBytes, err := base64.StdEncoding.DecodeString(encodedBody)
	if err != nil {
		t.Fatalf("decode shell.html body: %v", err)
	}
	if strings.Contains(string(htmlBytes), "dexLocal") {
		t.Fatal("shell.html unexpectedly had localBridgeJS injected")
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/shell.html", nil)
	ShellHandler().ServeHTTP(rec, req)
	assetMatch := regexp.MustCompile(`/assets/[^"']+\.js`).FindString(rec.Body.String())
	if assetMatch == "" {
		t.Fatal("shell.html did not reference a JS asset")
	}
	jsReq, err := json.Marshal(map[string]any{
		"op":      "static",
		"id":      "2",
		"method":  "GET",
		"url":     assetMatch,
		"headers": map[string][]string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd, resp = send(string(jsReq))
	if cmd != "staticResult" {
		t.Fatalf("js command = %q, want staticResult", cmd)
	}
	if status, _ := resp["status"].(float64); status != http.StatusOK {
		t.Fatalf("%s status = %v, want 200", assetMatch, resp["status"])
	}
}
