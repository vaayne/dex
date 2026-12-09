package session

import (
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

func TestGenUIExtensionTracks(t *testing.T) {
	t.Parallel()

	ext := GenUIExtension()
	if len(ext.Tools) != 1 || ext.Tools[0].Name != "genui_catalog" {
		t.Fatalf("unexpected tools: %+v", ext.Tools)
	}
	execTool := ext.Tools[0].Execute

	// Default / spec track returns the json-render catalog.
	res, err := execTool(t.Context(), nil, nil)
	if err != nil {
		t.Fatalf("default track: %v", err)
	}
	specText := ai.ContentText(res.Output, "")
	for _, want := range []string{"Dex Generative UI catalog reference", "Card", "Metric", "reply", "```spec"} {
		if !strings.Contains(specText, want) {
			t.Fatalf("spec track missing %q", want)
		}
	}

	// HTML track returns the concise HTML Artifact sandbox and Teapot token guide.
	res, err = execTool(t.Context(), map[string]any{"track": "html"}, nil)
	if err != nil {
		t.Fatalf("html track: %v", err)
	}
	htmlText := ai.ContentText(res.Output, "")
	for _, want := range []string{"Dex HTML Artifacts Guide", "connect-src 'none'", "--background:", "prefers-color-scheme: dark"} {
		if !strings.Contains(htmlText, want) {
			t.Fatalf("html track missing %q", want)
		}
	}
	if strings.Contains(htmlText, "AVAILABLE COMPONENTS") {
		t.Fatalf("html track should stay compact without the full json-render catalog")
	}
}
