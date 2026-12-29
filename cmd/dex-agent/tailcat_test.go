package main

import (
	"strings"
	"testing"
)

func TestDeviceEndpointRejectsOriginAndTailcatTogether(t *testing.T) {
	t.Parallel()
	// Given a machine config that sets both HTTPS Origin and Tailcat.
	d := device{
		Origin:   "https://dex.example.test",
		Tailcat:  "tcExampleAddress",
		RunnerID: "runner-1",
	}

	// When building a control-plane machine endpoint.
	_, err := d.endpoint("connect")

	// Then dex-agent rejects dual transport selection.
	if err == nil || !strings.Contains(err.Error(), "select only one machine transport") {
		t.Fatalf("endpoint() error = %v, want mutual-exclusion error", err)
	}
}
