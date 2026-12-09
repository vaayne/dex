package app_test

import (
	"strings"
	"testing"
)

func TestUserReadsGenerativeUICatalogInInteractiveSession(t *testing.T) {
	t.Parallel()

	// Given a Dex workspace with an interactive Web session.
	d := startDex(t, t.TempDir(), "")
	sessionID := d.newSession(t).ID

	// When the session calls genui_catalog with track "html".
	answer := taskTool(t, d, sessionID, "genui_catalog", map[string]any{"track": "html"})

	// Then it returns the generated HTML artifact sandbox and Teapot theme guide.
	for _, want := range []string{"Dex HTML Artifacts Guide", "connect-src 'none'", "--background:"} {
		if !strings.Contains(answer, want) {
			t.Fatalf("genui_catalog response missing %q:\n%s", want, answer)
		}
	}
}
