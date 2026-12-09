package app_test

import (
	"strings"
	"testing"
)

func TestUserReadsGenerativeUIGuideInInteractiveSession(t *testing.T) {
	t.Parallel()

	// Given a Dex workspace with an interactive Web session.
	d := startDex(t, t.TempDir(), "")
	sessionID := d.newSession(t).ID

	// When the session calls ui_guide.
	answer := taskTool(t, d, sessionID, "ui_guide", map[string]any{})

	// Then it returns the generated json-render catalog reference and rules.
	for _, want := range []string{"Dex Generative UI catalog reference", "Card", "Metric", "reply", "```spec"} {
		if !strings.Contains(answer, want) {
			t.Fatalf("ui_guide response missing %q:\n%s", want, answer)
		}
	}
}
