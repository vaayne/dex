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
		"/api/settings/runners/macbook/desktop/ws",
		"/api/settings/runners/local/desktop",
		"/api/settings/runners/local/desktop/ws",
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s without token = %d, want 401", path, res.Code)
		}
	}
}

func TestUserCannotOpenLegacyDesktopWebSocket(t *testing.T) {
	handler := server.New(server.Config{Token: "test-token-0123456789"})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/settings/runners/macbook/desktop/ws", nil)
	req.Header.Set("Authorization", "Bearer test-token-0123456789")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusNotFound {
		t.Fatalf("desktop/ws = %d, want 404", res.Code)
	}
}
