package server

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUserSeesLocalDesktopStatus(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tailremote"), []byte("#!/bin/sh\necho URL: https://runner.example.ts.net/\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	handler := New(Config{Token: "test-token-0123456789"})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/settings/runners/local/desktop", nil)
	req.Header.Set("Authorization", "Bearer test-token-0123456789")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("desktop status %d", res.Code)
	}
	var body struct {
		Supported bool   `json:"supported"`
		Running   bool   `json:"running"`
		URL       string `json:"tailRemoteUrl"`
		Hostname  string `json:"hostname"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Supported || !body.Running || body.URL != "https://runner.example.ts.net/" {
		t.Fatal("missing local TailRemote URL")
	}
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	if body.Hostname != hostname {
		t.Fatalf("local desktop hostname = %q, want %q", body.Hostname, hostname)
	}
}

func TestUserCannotSeeDirectCredentialsInDesktopStatus(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho 'Direct: enabled'\necho '- http://192.0.2.1:7443/?token=fixture'\n"
	if err := os.WriteFile(filepath.Join(dir, "tailremote"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	handler := New(Config{Token: "test-token-0123456789"})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/settings/runners/local/desktop", nil)
	req.Header.Set("Authorization", "Bearer test-token-0123456789")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || strings.Contains(res.Body.String(), "fixture") || strings.Contains(res.Body.String(), "tailRemoteUrl") {
		t.Fatal("Direct URL must stay on the Runner")
	}
}
