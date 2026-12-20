package oar

import (
	"context"
	"strings"
	"testing"
)

func TestRelayAndReadVoyage(t *testing.T) {
	var b strings.Builder
	input := `{"type":"text_delta","body":{"text":"hi"}}
`
	if err := Relay(context.Background(), "codex", "/tmp/project", "s1", strings.NewReader(input), &b); err != nil {
		t.Fatal(err)
	}
	h, records, reason, err := ReadVoyage(strings.NewReader(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if h.Runtime != "codex" || h.SessionID != "s1" || reason != "completed" || len(records) != 1 {
		t.Fatalf("unexpected voyage: %#v %#v %q", h, records, reason)
	}
}
