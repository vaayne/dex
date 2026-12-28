package server_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/server"
)

func TestUserCanUseAnOwnerTokenWithAnCLIPrefix(t *testing.T) {
	t.Parallel()
	// Given a custom Owner token that starts with the CLI grant prefix.
	const owner = "dex_at_test-owner"
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := account.InitializeInstallation(t.Context(), conn, owner); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.New(server.Config{AccountDB: conn}))
	defer srv.Close()

	// When a caller presents a bearer, only the configured Owner token can access the Owner API.
	for _, tc := range []struct {
		bearer string
		status int
	}{{owner, http.StatusOK}, {"dex_at_test-other", http.StatusUnauthorized}} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/api/health", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tc.bearer)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Fatalf("Owner API returned %d, want %d", resp.StatusCode, tc.status)
		}
	}
}
