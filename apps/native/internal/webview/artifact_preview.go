package webview

import (
	"strconv"
	"strings"
	"uuid"

	"github.com/recally-io/dex/internal/artifact"
)

const (
	artifactPreviewScheme  = "dex-artifact"
	artifactPreviewUA      = "DexHtmlPreview/2"
	artifactPreviewRouteUA = "DexArtifactPreviewRoute/1"
	artifactPreviewLimit   = 5 << 20
	artifactInlineLimit    = 512 << 10
)

func supportsArtifactPreview(platform, version string, config Config) bool {
	return config.Embedded && config.DownloadArtifact != nil && config.ArtifactPreviewRoute != nil && supportsAppleArtifactViewer(platform, version)
}

// SupportsArtifactViewer reports whether this OS offers the standalone viewer.
func SupportsArtifactViewer(platform, version string) bool {
	return platform == "android" || supportsAppleArtifactViewer(platform, version)
}

func supportsAppleArtifactViewer(platform, version string) bool {
	if platform == "darwin" {
		return true
	}
	if platform != "ios" {
		return false
	}
	// Before iOS 18.4 WebKit does not expose the public file picker veto.
	parts := strings.Split(version, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return false
	}
	for _, part := range parts {
		if part == "" || strings.ContainsFunc(part, func(r rune) bool { return r < '0' || r > '9' }) {
			return false
		}
	}
	major, majorErr := strconv.Atoi(parts[0])
	minor, minorErr := strconv.Atoi(parts[1])
	return majorErr == nil && minorErr == nil && (major > 18 || major == 18 && minor >= 4)
}

type artifactPreviewRequest struct {
	id      string
	version int
	limit   int64
}

func parseArtifactPreviewURL(raw string) (artifactPreviewRequest, bool) {
	rest, ok := strings.CutPrefix(raw, artifactPreviewScheme+"://")
	if !ok {
		return artifactPreviewRequest{}, false
	}
	host, rest, ok := strings.Cut(rest, "/")
	if !ok {
		return artifactPreviewRequest{}, false
	}
	var limit int64
	switch host {
	case "inline":
		limit = artifactInlineLimit
	case "viewer":
		limit = artifactPreviewLimit
	default:
		return artifactPreviewRequest{}, false
	}
	path, ok := strings.CutPrefix(rest, "api/artifacts/")
	if !ok {
		return artifactPreviewRequest{}, false
	}
	id, versionText, ok := strings.Cut(path, "/versions/")
	artifactID, idErr := uuid.Parse(id)
	n, versionErr := strconv.Atoi(versionText)
	if !ok || idErr != nil || versionErr != nil || n <= 0 || raw != artifactPreviewScheme+"://"+host+artifact.VersionURL(artifactID.String(), n) {
		return artifactPreviewRequest{}, false
	}
	return artifactPreviewRequest{id: artifactID.String(), version: n, limit: limit}, true
}
