package prompts

import (
	"strings"
	"testing"
)

func TestRolesNonEmptyAndClean(t *testing.T) {
	t.Parallel()
	roles := map[string]string{
		"main":        MainRole(),
		"coordinator": CoordinatorRole(),
		"work":        WorkRole(),
		"delivery":    DeliveryRole(),
		"child":       ChildRole(),
		"memory":      ProjectMemoryRole(),
	}
	for name, body := range roles {
		if strings.TrimSpace(body) == "" {
			t.Fatalf("role %q is empty", name)
		}
		if strings.Contains(body, "Default to direct work") {
			t.Fatalf("role %q still contains 'Default to direct work'", name)
		}
	}
}

func TestTemplatesCatalogAndLookup(t *testing.T) {
	t.Parallel()
	list := Templates()
	if len(list) != 3 {
		t.Fatalf("len(Templates()) = %d, want 3", len(list))
	}
	wantIDs := []string{"assistant", "coder", "researcher"}
	for i, wantID := range wantIDs {
		tpl := list[i]
		if tpl.ID != wantID {
			t.Fatalf("Templates()[%d].ID = %q, want %q", i, tpl.ID, wantID)
		}
		if tpl.Version < 1 {
			t.Fatalf("template %q version = %d, want >= 1", tpl.ID, tpl.Version)
		}
		if tpl.Name == "" || tpl.Summary == "" || tpl.Instructions == "" {
			t.Fatalf("template %q has empty metadata or instructions", tpl.ID)
		}
		got, ok := LookupTemplate(wantID)
		if !ok || got != tpl {
			t.Fatalf("LookupTemplate(%q) = (%+v, %v), want (%+v, true)", wantID, got, ok, tpl)
		}
	}
	if _, ok := LookupTemplate("unknown"); ok {
		t.Fatal("LookupTemplate(unknown) = true, want false")
	}
	// Mutating returned slice must not affect package catalog.
	list[0].Name = "mutated"
	if again := Templates(); again[0].Name != "Assistant" {
		t.Fatalf("Templates() mutated package state: %q", again[0].Name)
	}
}
