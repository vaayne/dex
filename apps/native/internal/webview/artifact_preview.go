package webview

import (
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
	"time"
)

// ArtifactPreviewLimit is the maximum HTML size for a Native preview.
const ArtifactPreviewLimit = 5 << 20

const (
	artifactPreviewPrefix = "data:text/html;charset=utf-8;base64,"
	artifactPendingLimit  = 64
	artifactPendingTTL    = 10 * time.Second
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
// Each trusted action grants one response, even when cards use identical URLs.
// WebKit does not expose a shared frame ID across the two callbacks.
type artifactPreviewPermits map[[sha256.Size]byte][]time.Time

func (p artifactPreviewPermits) pending(digest [sha256.Size]byte, cutoff time.Time) []time.Time {
	pending := p[digest]
	for len(pending) != 0 && !pending[0].After(cutoff) {
		pending = pending[1:]
	}
	if len(pending) == 0 {
		delete(p, digest)
		return nil
	}
	p[digest] = pending
	return pending
}

func (p artifactPreviewPermits) allowAction(raw, method string, sourceIsWorkspaceMain, targetIsChild, normalLoad bool) bool {
	if p == nil || !sourceIsWorkspaceMain || !targetIsChild || !normalLoad || method != "GET" {
		return false
	}
	payload, ok := strings.CutPrefix(raw, artifactPreviewPrefix)
	if !ok || len(payload) > base64.StdEncoding.EncodedLen(ArtifactPreviewLimit) {
		return false
	}
	now := time.Now()
	cutoff := now.Add(-artifactPendingTTL)
	count := 0
	for digest := range p {
		count += len(p.pending(digest, cutoff))
	}
	if count >= artifactPendingLimit {
		return false
	}
	// Accept the exact format produced by the browser's btoa, not general data URLs.
	body, err := base64.StdEncoding.Strict().DecodeString(payload)
	if err != nil || len(body) > ArtifactPreviewLimit || strings.ContainsAny(payload, "\r\n") {
		return false
	}
	digest := sha256.Sum256([]byte(raw))
	p[digest] = append(p[digest], now)
	return true
}

func (p artifactPreviewPermits) allowResponse(raw, mime string, main, canShow bool) bool {
	if main || !strings.HasPrefix(raw, artifactPreviewPrefix) || len(raw) > len(artifactPreviewPrefix)+base64.StdEncoding.EncodedLen(ArtifactPreviewLimit) {
		return false
	}
	digest := sha256.Sum256([]byte(raw))
	pending := p.pending(digest, time.Now().Add(-artifactPendingTTL))
	switch len(pending) {
	case 0:
		return false
	case 1:
		delete(p, digest)
	default:
		p[digest] = pending[1:]
	}
	return mime == "text/html" && canShow
}
