package webview

import (
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
)

const (
	artifactPreviewPrefix = "data:text/html;charset=utf-8;base64,"
	artifactPreviewLimit  = 5 << 20
)

func supportsArtifactPreview(platform, version string, config Config) bool {
	return config.Embedded && supportsAppleArtifactViewer(platform, version)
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

// artifactPreviewPermits pairs action and response callbacks for initial loads.
// The digest is not a frame identity. Never grant two pending loads of the same URL.
type artifactPreviewPermits map[[sha256.Size]byte]struct{}

func (p artifactPreviewPermits) allowAction(raw, method string, sourceIsWorkspaceMain, targetIsChild, normalLoad bool) bool {
	if p == nil || !sourceIsWorkspaceMain || !targetIsChild || !normalLoad || method != "GET" || len(p) >= 8 {
		return false
	}
	payload, ok := strings.CutPrefix(raw, artifactPreviewPrefix)
	if !ok || len(payload) > base64.StdEncoding.EncodedLen(artifactPreviewLimit) {
		return false
	}
	// Accept the exact format produced by the browser's btoa, not general data URLs.
	body, err := base64.StdEncoding.Strict().DecodeString(payload)
	if err != nil || len(body) > artifactPreviewLimit || strings.ContainsAny(payload, "\r\n") {
		return false
	}
	digest := sha256.Sum256([]byte(raw))
	if _, exists := p[digest]; exists {
		return false
	}
	p[digest] = struct{}{}
	return true
}

func (p artifactPreviewPermits) allowResponse(raw, mime string, main, canShow bool) bool {
	if main || !strings.HasPrefix(raw, artifactPreviewPrefix) || len(raw) > len(artifactPreviewPrefix)+base64.StdEncoding.EncodedLen(artifactPreviewLimit) {
		return false
	}
	digest := sha256.Sum256([]byte(raw))
	if _, exists := p[digest]; !exists {
		return false
	}
	delete(p, digest)
	return mime == "text/html" && canShow
}
