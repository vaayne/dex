package webview

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

func TestUserHTMLPreviewRequiresASupportedNativeSurface(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		platform, version            string
		embedded, inline, standalone bool
	}{
		{"darwin", "", true, true, true},
		{"darwin", "", false, false, true},
		{"ios", "18.3.2", true, false, false},
		{"ios", "18.4", true, true, true},
		{"ios", "26.unknown", true, false, false},
		{"android", "", true, false, true},
		{"linux", "", true, false, false},
	} {
		inline := supportsArtifactPreview(tc.platform, tc.version, Config{Embedded: tc.embedded})
		standalone := SupportsArtifactViewer(tc.platform, tc.version)
		if inline != tc.inline || standalone != tc.standalone {
			t.Errorf("%s %s (embedded %t): inline = %t, standalone = %t; want %t, %t", tc.platform, tc.version, tc.embedded, inline, standalone, tc.inline, tc.standalone)
		}
	}
	if got, ok := CanonicalOrigin("https://ARTIFACT-PREVIEW.DEX.INTERNAL:8443", true); ok {
		t.Errorf("accepted reserved Android preview workspace %q", got)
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
	for i, url := range []string{one, one, two} {
		if !p.allowAction(url, http.MethodGet, true, true, true) {
			t.Fatalf("pending load %d rejected, including concurrent loads of the same URL", i+1)
		}
	}
	if p.allowResponse(other, "text/html", false, true) || p.allowResponse(one, "text/html", true, true) {
		t.Fatal("cannot use a child preview grant for another URL or a main frame")
	}
	for i, url := range []string{two, one, one} {
		if !p.allowResponse(url, "text/html", false, true) {
			t.Fatalf("response %d did not match its child document grant", i+1)
		}
	}
	if p.allowResponse(one, "text/html", false, true) {
		t.Fatal("responses consume their grants")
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
	oversize := artifactPreviewPrefix + base64.StdEncoding.EncodeToString(make([]byte, ArtifactPreviewLimit+1))
	atLimit := artifactPreviewPrefix + base64.StdEncoding.EncodeToString(make([]byte, ArtifactPreviewLimit))
	if p.allowAction(oversize, http.MethodGet, true, true, true) || !p.allowAction(atLimit, http.MethodGet, true, true, true) {
		t.Fatal("the initial load must enforce the same 5 MiB limit as the card")
	}
	clear(p)
	if p.allowResponse(atLimit, "text/html", false, true) {
		t.Fatal("a workspace reset must clear pending preview responses")
	}
}

func TestUserHTMLPreviewRecoversAfterCancelledLoadsInLongChats(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := make(artifactPreviewPermits)
		url := func(i int) string {
			return artifactPreviewPrefix + base64.StdEncoding.EncodeToString(fmt.Appendf(nil, "<p>Artifact %d</p>", i))
		}
		// A long chat may mount far more than eight cards before any response.
		for i := range 12 {
			if !p.allowAction(url(i), http.MethodGet, true, true, true) {
				t.Fatalf("card %d was rejected in a long chat", i+1)
			}
		}
		// Synthetic time advances without wall-clock waiting. Cancelled loads
		// leave no response; neither late responses nor capacity stay granted.
		time.Sleep(11 * time.Second)
		if p.allowResponse(url(0), "text/html", false, true) {
			t.Fatal("a late response used an expired grant")
		}
		if !p.allowAction(url(12), http.MethodGet, true, true, true) ||
			!p.allowResponse(url(12), "text/html", false, true) ||
			p.allowResponse(url(1), "text/html", false, true) {
			t.Fatal("cancelled cards prevented a fresh card or left an expired grant")
		}
	})
}
