package webview

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

func TestUserHTMLPreviewRequiresASupportedAppleEmbeddedWorkspace(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, platform, version, origin, token string
		embedded, want                         bool
	}{
		{"mac remote", "darwin", "", "https://dex.example", "fixture", true, true},
		{"mac anonymous loopback", "darwin", "", "http://127.0.0.1", "", true, true},
		{"mac local", "darwin", "", LocalTarget, "", true, true},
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
	oversize := artifactPreviewPrefix + base64.StdEncoding.EncodeToString(make([]byte, artifactPreviewLimit+1))
	atLimit := artifactPreviewPrefix + base64.StdEncoding.EncodeToString(make([]byte, artifactPreviewLimit))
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
		for i := range 64 {
			if !p.allowAction(url(i), http.MethodGet, true, true, true) {
				t.Fatalf("card %d was rejected before pending capacity was reached", i+1)
			}
		}
		if p.allowAction(url(0), http.MethodGet, true, true, true) {
			t.Fatal("duplicate URLs must also count toward pending capacity")
		}
		// Synthetic time advances without wall-clock waiting. Cancelled loads
		// leave no response; neither late responses nor capacity stay granted.
		time.Sleep(11 * time.Second)
		if p.allowResponse(url(0), "text/html", false, true) {
			t.Fatal("a late response used an expired grant")
		}
		if !p.allowAction(url(64), http.MethodGet, true, true, true) ||
			!p.allowResponse(url(64), "text/html", false, true) ||
			p.allowResponse(url(1), "text/html", false, true) {
			t.Fatal("cancelled cards prevented a fresh card or left an expired grant")
		}
	})
}

func TestUserStandaloneArtifactViewerGatesOldIOSAndAllowsAndroid(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		platform, version string
		supported         bool
	}{
		{"darwin", "", true}, {"ios", "17.0", false}, {"ios", "18.3.2", false}, {"ios", "18.4", true},
		{"ios", "26.5", true}, {"android", "", true}, {"linux", "", false},
	} {
		if got := SupportsArtifactViewer(tc.platform, tc.version); got != tc.supported {
			t.Errorf("standalone support on %s %s = %t, want %t", tc.platform, tc.version, got, tc.supported)
		}
	}
	if got, ok := CanonicalOrigin("https://ARTIFACT-PREVIEW.DEX.INTERNAL:8443", true); ok {
		t.Errorf("accepted reserved Android preview workspace %q", got)
	}
}
