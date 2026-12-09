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

	// When the session calls genui_catalog.
	answer := taskTool(t, d, sessionID, "genui_catalog", map[string]any{})

	// Then it returns the generated json-render catalog reference and rules.
	for _, want := range []string{"Dex Generative UI catalog reference", "Card", "Metric", "reply", "```spec"} {
		if !strings.Contains(answer, want) {
			t.Fatalf("genui_catalog response missing %q:\n%s", want, answer)
		}
	}
}
