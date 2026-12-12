package webview

import (
	"bytes"
	"context"
	"errors"

	"github.com/nsgo-dev/nsgo/core"
)

const dexArtifactPreviewComponent = "DexArtifactPreviewView"
const artifactViewerUA = "DexArtifactViewer/1"

// ErrArtifactTooLarge indicates that a bounded Artifact transfer hit its size limit.
var ErrArtifactTooLarge = errors.New("artifact exceeds the size limit")

// ArtifactDownload is the bounded transfer for the mounted workspace.
type ArtifactDownload func(ctx context.Context, artifactID string, version int, maxBytes int64) (data []byte, contentType string, err error)

// ArtifactPreview renders verified HTML in an isolated native view. Its owner must
// unmount it and cancel any outstanding transfer when the workspace changes.
func ArtifactPreview(_ *core.Scope, data []byte, onFailure func()) core.Node {
	return core.Native{Component: dexArtifactPreviewComponent, Props: map[string]any{"html": bytes.Clone(data)},
		TestID: "dex-artifact-preview", Style: core.Style{FlexGrow: 1}, OnEvent: func(name string, _ any) {
			if name == "failure" && onFailure != nil {
				onFailure()
			}
		}, OnError: func(error) {
			if onFailure != nil {
				onFailure()
			}
		},
	}
}
