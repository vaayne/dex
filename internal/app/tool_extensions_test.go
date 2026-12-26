package app

import (
	"slices"
	"testing"

	"github.com/vaayne/dex/internal/engine"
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

func TestUserDreamRemovesSavedTaskExtension(t *testing.T) {
	t.Parallel()
	// Given a Dream input that must remove any prior interactive selection.
	edit := inputExtensions(engine.Input{Origin: "dream"})

	if !slices.Contains(edit.Remove, "tasks") {
		t.Fatalf("Dream does not remove tasks: %v", edit.Remove)
	}
}

func TestUserOnlyGetsPreviewToolsForInteractiveOwnerInput(t *testing.T) {
	t.Parallel()
	for _, in := range []engine.Input{{Origin: "web", OwnerInput: true}, {Origin: "event:push", OwnerInput: true}, {Origin: "dream", OwnerInput: true}, {Origin: "web"}} {
		edit := inputExtensions(in)
		want := in.Origin == "web" && in.OwnerInput
		for _, ext := range []string{"previews", "prompts"} {
			if slices.Contains(edit.Add, ext) != want || slices.Contains(edit.Remove, ext) == want {
				t.Fatalf("%s selection for %s owner=%v: %+v", ext, in.Origin, in.OwnerInput, edit)
			}
		}
	}
}
