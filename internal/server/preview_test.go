package server

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPreviewAccess(t *testing.T) {
	for _, tt := range []struct {
		method, token, bearer, site, body string
		want                              int
	}{
		{"POST", "", "", "", "{}", 403},
		{"GET", "", "", "", "", 403},
		{"DELETE", "", "", "", "", 403},
		{"POST", "admin", "", "", "{}", 401},
		{"GET", "admin", "machine", "", "", 401},
		{"DELETE", "admin", "machine", "", "", 401},
		{"POST", "admin", "machine", "", "{}", 401},
		{"POST", "admin", "admin", "cross-site", "{}", 403},
		{"DELETE", "admin", "admin", "cross-site", "", 403},
		{"POST", "admin", "admin", "", `{"source":"a","target":"b","port":3000,"host":"example.com"}`, 400},
		{"POST", "admin", "admin", "", `{"port":"3000"}`, 400},
		{"POST", "admin", "admin", "", `{"port":30.5}`, 400},
	} {
		path := "/api/settings/previews"
		if tt.method == "DELETE" {
			path += "/example"
		}
		r := httptest.NewRequestWithContext(t.Context(), tt.method, path, strings.NewReader(tt.body))
		r.Header.Set("Content-Type", "application/json")
		if tt.bearer != "" {
			r.Header.Set("Authorization", "Bearer "+tt.bearer)
		}
		if tt.site != "" {
			r.Header.Set("Sec-Fetch-Site", tt.site)
		}
		w := httptest.NewRecorder()
		New(Config{Token: tt.token}).ServeHTTP(w, r)
		if w.Code != tt.want {
			t.Errorf("%+v: %d %s", tt, w.Code, w.Body.String())
		}
	}
}
