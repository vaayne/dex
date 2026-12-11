package webview

import (
	"encoding/base64"
	"net/http"
	"testing"
)

func TestUserHTMLPreviewRequiresAnAuthenticatedAppleEmbeddedWorkspace(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, platform, version, origin, token string
		embedded, want                         bool
	}{
		{"mac remote", "darwin", "", "https://dex.example", "fixture", true, true},
		{"mac anonymous loopback", "darwin", "", "http://127.0.0.1", "", true, false},
		{"mac local", "darwin", "", LocalTarget, "", true, false},
		{"nonembedded", "darwin", "", "https://dex.example", "fixture", false, false},
		{"iOS older than picker veto", "ios", "18.3.2", "https://dex.example", "fixture", true, false},
		{"iOS picker veto", "ios", "18.4", "https://dex.example", "fixture", true, true},
		{"iOS current", "ios", "26.5", "https://dex.example", "fixture", true, true},
		{"unknown iOS", "ios", "26.unknown", "https://dex.example", "fixture", true, false},
		{"Android", "android", "", "https://dex.example", "fixture", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			config := Config{Origin: tc.origin, AuthToken: tc.token, Embedded: tc.embedded}
			if got := supportsArtifactPreview(tc.platform, tc.version, config); got != tc.want {
				t.Fatalf("preview offered = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestUserHTMLPreviewAllowsOnlyItsInitialDataResponse(t *testing.T) {
	t.Parallel()
	dataURL := func(body string) string {
		return artifactPreviewPrefix + base64.StdEncoding.EncodeToString([]byte(body))
	}
	one, two, other := dataURL("<h1>One</h1>"), dataURL("<h1>Two</h1>"), dataURL("<h1>Other</h1>")
	p := make(artifactPreviewPermits)
	if p.allowAction(one, http.MethodGet, false, true, true) || p.allowAction(one, http.MethodGet, true, false, true) ||
		p.allowAction(one, http.MethodPost, true, true, true) || p.allowAction(one, http.MethodGet, true, true, false) ||
		p.allowAction("data:text/plain;base64,YQ==", http.MethodGet, true, true, true) ||
		p.allowAction(artifactPreviewPrefix+"!", http.MethodGet, true, true, true) ||
		p.allowResponse(one, "text/html", false, true) {
		t.Fatal("allowed a navigation outside of the preview's initial-load contract")
	}
	if !p.allowAction(one, http.MethodGet, true, true, true) ||
		p.allowAction(one, http.MethodGet, true, true, true) || !p.allowAction(two, http.MethodGet, true, true, true) {
		t.Fatal("each distinct pending document must have exactly one initial-load grant")
	}
	if p.allowResponse(other, "text/html", false, true) || p.allowResponse(one, "text/html", true, true) ||
		!p.allowResponse(two, "text/html", false, true) || !p.allowResponse(one, "text/html", false, true) ||
		p.allowResponse(one, "text/html", false, true) {
		t.Fatal("responses must match and consume their own child document grant")
	}
	for _, tc := range []struct {
		mime    string
		canShow bool
	}{{"text/plain", true}, {"text/html", false}} {
		if !p.allowAction(one, http.MethodGet, true, true, true) || p.allowResponse(one, tc.mime, false, tc.canShow) ||
			p.allowResponse(one, "text/html", false, true) {
			t.Fatal("an unsupported response must not use or leave a grant")
		}
	}
	oversize := artifactPreviewPrefix + base64.StdEncoding.EncodeToString(make([]byte, artifactPreviewLimit+1))
	atLimit := artifactPreviewPrefix + base64.StdEncoding.EncodeToString(make([]byte, artifactPreviewLimit))
	if p.allowAction(oversize, http.MethodGet, true, true, true) || !p.allowAction(atLimit, http.MethodGet, true, true, true) {
		t.Fatal("the initial load must enforce the same 512 KiB limit as the card")
	}
	clear(p)
	if p.allowResponse(atLimit, "text/html", false, true) {
		t.Fatal("a workspace reset must clear pending preview responses")
	}
}
