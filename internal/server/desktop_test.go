package server_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/recally-io/dex/internal/server"
)

func TestUserDesktopEndpointsRequireTheAccessToken(t *testing.T) {
	handler := server.New(server.Config{Token: "test-token-0123456789"})
	for _, path := range []string{
		"/api/settings/runners/macbook/desktop",
		"/api/settings/runners/local/desktop",
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s without token = %d, want 401", path, res.Code)
		}
	}
}
