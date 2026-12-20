package oar

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func TestRelayRejectsMalformedProviderLine(t *testing.T) {
	var b strings.Builder
	if err := Relay(context.Background(), "codex", "/tmp/project", "s1", strings.NewReader("not-json\\n"), &b); err == nil {
		t.Fatal("malformed provider line accepted")
	}
}

func TestExitStatusMapping(t *testing.T) {
	if got := ExitStatus(nil); got != "success" {
		t.Fatal(got)
	}
	if got := ExitStatus(&exec.ExitError{}); got == "success" || !strings.HasPrefix(got, "exit_") {
		t.Fatal(got)
	}
}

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
