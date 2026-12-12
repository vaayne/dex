package webview

import (
	"context"
	"strings"
	"testing"
)

func TestUserGetsOnlySupportedNativeHTMLPreviewModes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, platform, version, origin, token string
		embedded, hasDownload, inline, viewer  bool
	}{
		{"mac remote", "darwin", "", "https://dex.example", "fixture", true, true, true, true},
		{"mac anonymous loopback", "darwin", "", "http://127.0.0.1", "", true, true, true, true},
		{"mac local", "darwin", "", LocalTarget, "", true, true, true, true},
		{"mac nonembedded", "darwin", "", "https://dex.example", "fixture", false, true, false, true},
		{"mac missing transfer", "darwin", "", "https://dex.example", "fixture", true, false, false, true},
		{"iOS older than picker veto", "ios", "18.3.2", "https://dex.example", "fixture", true, true, false, false},
		{"iOS picker veto", "ios", "18.4", "https://dex.example", "fixture", true, true, true, true},
		{"iOS current", "ios", "26.5", LocalTarget, "", true, true, true, true},
		{"unknown iOS", "ios", "26.unknown", "https://dex.example", "fixture", true, true, false, false},
		{"Android", "android", "", "https://dex.example", "fixture", true, true, false, true},
		{"unsupported OS", "linux", "", "https://dex.example", "fixture", true, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			config := Config{Origin: tc.origin, AuthToken: tc.token, Embedded: tc.embedded, ArtifactPreviewRoute: func() string { return "/" }}
			if tc.hasDownload {
				config.DownloadArtifact = func(context.Context, string, int, int64) ([]byte, string, error) { return nil, "", nil }
			}
			if got := supportsArtifactPreview(tc.platform, tc.version, config); got != tc.inline {
				t.Errorf("inline Artifact preview = %t, want %t", got, tc.inline)
			}
			if got := SupportsArtifactViewer(tc.platform, tc.version); got != tc.viewer {
				t.Errorf("standalone Artifact viewer = %t, want %t", got, tc.viewer)
			}
		})
	}
	if supportsArtifactPreview("darwin", "", Config{Embedded: true, DownloadArtifact: func(context.Context, string, int, int64) ([]byte, string, error) { return nil, "", nil }}) {
		t.Error("inline Artifact preview advertised without a native route grant supplier")
	}
}

func TestUserHTMLPreviewAcceptsOnlyCanonicalVersionURLs(t *testing.T) {
	t.Parallel()
	const id = "49b8a932-8c61-403e-bed5-ed911758f919"
	const path = "/api/artifacts/" + id + "/versions/"
	for host, limit := range map[string]int64{"inline": 512 << 10, "viewer": 5 << 20} {
		if req, ok := parseArtifactPreviewURL("dex-artifact://" + host + path + "1"); !ok || req.id != id || req.version != 1 || req.limit != limit {
			t.Fatalf("%s: got %+v, %t", host, req, ok)
		}
	}
	const base = "dex-artifact://inline" + path
	for _, url := range []string{
		base + "0", base + "-1", base + "01", base + "+1", base + "%31", base + "99999999999999999999999", base + "1/", base + "1?", base + "1#", base + "1#abc", base + "1?x=1",
		"DEX-ARTIFACT://inline" + path + "1", "dex-artifact://INLINE" + path + "1", "dex-artifact://inline:443" + path + "1", "dex-artifact://user@inline" + path + "1", "dex-artifact://other" + path + "1",
		"dex-artifact://inline/api//artifacts/" + id + "/versions/1", "dex-artifact://inline/api/artifacts/" + strings.ToUpper(id) + "/versions/1", "dex-artifact://inline/api/artifacts/%34" + id[1:] + "/versions/1",
		"dex-artifact://inline/api/%61rtifacts/" + id + "/versions/1", "dex-artifact://inline/api/artifacts/" + id + "/x/../versions/1",
	} {
		if _, ok := parseArtifactPreviewURL(url); ok {
			t.Errorf("accepted noncanonical %q", url)
		}
	}
}

func TestUserCannotSelectTheAndroidPreviewHostAsAWorkspace(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"https://artifact-preview.dex.internal", "https://ARTIFACT-PREVIEW.DEX.INTERNAL:443/", "https://artifact-preview.dex.internal:8443"} {
		if got, ok := CanonicalOrigin(raw, true); ok {
			t.Errorf("accepted %q as %q", raw, got)
		}
	}
}
