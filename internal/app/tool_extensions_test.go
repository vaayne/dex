package app

import (
	"slices"
	"testing"

	"github.com/recally-io/dex/internal/engine"
)

func TestInputExtensionsStripsPersistedAutomationCheck(t *testing.T) {
	t.Parallel()
	// Given a non-dream input (such as a user message in a pre-upgrade Automation session).
	edit := inputExtensions(engine.Input{Origin: "web", Source: "dex:default/chat/42"})

	// Then automation-check is explicitly stripped and automations is restored.
	if !slices.Contains(edit.Remove, "automation-check") {
		t.Fatalf("Remove = %v, want automation-check", edit.Remove)
	}
	if !slices.Contains(edit.Add, "automations") {
		t.Fatalf("Add = %v, want automations", edit.Add)
	}
}
