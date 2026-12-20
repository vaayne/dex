package oar

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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

func TestDetectReportsProviderSessionCapabilities(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"codex", "agy"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\necho test-version\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	runtimes, err := Detect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(runtimes) != 2 || runtimes[0].SessionCapabilities == nil || runtimes[1].SessionCapabilities == nil {
		t.Fatalf("capabilities: %+v", runtimes)
	}
	if !runtimes[0].SessionCapabilities.Controls["compact"] {
		t.Fatal("codex compact capability missing")
	}
	if runtimes[1].SessionCapabilities.Refused["compact"] != "unsupported" {
		t.Fatal("agy compact refusal missing")
	}
}
