package server

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/db"
)

func TestUserSeesLocalDesktopStatus(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tailremote"), []byte("#!/bin/sh\necho URL: https://runner.example.ts.net/\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	handler := localDesktopHandler(t)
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
		Addresses []struct {
			Kind string `json:"kind"`
			URL  string `json:"url"`
		} `json:"addresses"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Supported || !body.Running || body.URL != "https://runner.example.ts.net/" {
		t.Fatal("missing local TailRemote URL")
	}
	if len(body.Addresses) != 1 || body.Addresses[0].Kind != "tailscale" || body.Addresses[0].URL != body.URL {
		t.Fatalf("local desktop addresses = %+v, want the Tailnet URL listed", body.Addresses)
	}
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	if body.Hostname != hostname {
		t.Fatalf("local desktop hostname = %q, want %q", body.Hostname, hostname)
	}
}

func TestUserChoosesDirectDesktopAddressWithoutLeakingTokenElsewhere(t *testing.T) {
	// Given a Direct-only host, the viewing device needs the token-bearing
	// URL itself, but it must appear nowhere else in the response.
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"echo 'URL:      (unavailable)'\n" +
		"echo 'Direct:   enabled (port 7444)'\n" +
		"echo '  - http://192.168.1.42:7444/?token=fixturetoken1'\n"
	if err := os.WriteFile(filepath.Join(dir, "tailremote"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	handler := localDesktopHandler(t)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/settings/runners/local/desktop", nil)
	req.Header.Set("Authorization", "Bearer test-token-0123456789")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("desktop status %d", res.Code)
	}
	var body struct {
		Running   bool   `json:"running"`
		URL       string `json:"tailRemoteUrl"`
		Hint      string `json:"hint"`
		Addresses []struct {
			Kind string `json:"kind"`
			URL  string `json:"url"`
		} `json:"addresses"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Running || body.URL != "" || len(body.Addresses) != 1 || body.Addresses[0].Kind != "direct" ||
		body.Addresses[0].URL != "http://192.168.1.42:7444/?token=fixturetoken1" {
		t.Fatalf("desktop status = %+v, want one Direct address and no Tailnet URL", body)
	}
	if strings.Count(res.Body.String(), "fixturetoken1") != 1 || strings.Contains(body.Hint, "fixturetoken1") {
		t.Fatal("Direct token leaked outside the address URL")
	}
}

func localDesktopHandler(t *testing.T) http.Handler {
	t.Helper()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := account.InitializeInstallation(ctx, conn, "test-token-0123456789"); err != nil {
		t.Fatal(err)
	}
	return New(Config{AccountDB: conn})
}
