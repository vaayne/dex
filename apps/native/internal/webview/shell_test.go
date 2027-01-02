package webview

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
