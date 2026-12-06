package server_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/recally-io/dex/internal/server"
)

func TestUserCanUseAnOwnerTokenWithAnAcpPrefix(t *testing.T) {
	t.Parallel()
	// Given a custom Owner token that starts with the ACP grant prefix.
	const owner = "dex_at_test-owner"
	srv := httptest.NewServer(server.New(server.Config{Token: owner}))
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
