package engine

import (
	"strings"
	"testing"
)

func TestFormatRunnerPrompt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, id, want string
	}{
		{"Prod Mac", "prod-mac", "You work on Runner Prod Mac (prod-mac). "},
		{"local", "local", "You work on Runner local. "},
		{"", "", "You work on the Bot's default Runner. "},
	} {
		if got := formatRunnerPrompt(tc.name, tc.id); !strings.HasPrefix(got, tc.want) {
			t.Fatalf("formatRunnerPrompt(%q, %q) = %q, want prefix %q", tc.name, tc.id, got, tc.want)
		}
	}
}
