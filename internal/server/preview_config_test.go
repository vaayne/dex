package server

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUserCannotEnablePreviewWithoutAccessToken(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequestWithContext(t.Context(), "PUT", "https://dex.example.org/api/settings/preview", strings.NewReader(`{"domain":"preview.example.org"}`))
	r.Header.Set("Origin", "https://dex.example.org")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	New(Config{}).ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("enable without token: got %d, want 403", w.Code)
	}
}
