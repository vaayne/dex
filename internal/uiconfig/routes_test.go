package uiconfig

import "testing"

func TestManifestResolvesCanonicalAndLegacyRoutes(t *testing.T) {
	t.Parallel()
	m := Manifest()

	cases := []struct {
		raw       string
		wantPath  string
		wantOwner RouteOwner
		wantID    string
	}{
		{"/", "/b/default", RouteOwnerSurface, "bot-main"},
		{"/board", "/board", RouteOwnerSurface, "board"},
		{"/board?bot=alpha", "/board?bot=alpha", RouteOwnerSurface, "board"},
		{"/settings", "/settings", RouteOwnerNative, "settings-index"},
		{"/settings/general", "/settings/general", RouteOwnerNative, "settings-general"},
		{"/bots", "/bots", RouteOwnerNative, "bots"},
		{"/b/default", "/b/default", RouteOwnerSurface, "bot-main"},
		{"/b/default/", "/b/default", RouteOwnerSurface, "bot-main"},
		{"/b/default/s/42", "/b/default/s/42", RouteOwnerSurface, "bot-session"},
		{"/b/default/event/7?subscriptionId=sub_1", "/b/default/event/7?subscriptionId=sub_1", RouteOwnerSurface, "bot-event-session"},
		{"/board/T-12", "/board/T-12", RouteOwnerSurface, "task-detail"},
		{"/tasks/T-12", "/board/T-12", RouteOwnerSurface, "task-detail"},
		{"/artifacts?artifact=abc&version=2", "/artifacts?artifact=abc&version=2", RouteOwnerSurface, "artifacts"},
		{"/b/alpha/artifacts?artifact=abc&version=2", "/artifacts?artifact=abc&version=2", RouteOwnerSurface, "artifacts"},
		{"/b/alpha/skills", "/b/alpha/integrations?section=skills", RouteOwnerSurface, "bot-integrations"},
		{"/b/alpha/channels", "/b/alpha/bot#channels", RouteOwnerSurface, "bot-settings"},
		{"/b/alpha/secrets", "/b/alpha/integrations?section=secrets", RouteOwnerSurface, "bot-integrations"},
		{"/b/alpha/automations", "/automations?bot=alpha", RouteOwnerSurface, "automations"},
		{"/b/alpha/sessions", "/sessions?bot=alpha", RouteOwnerSurface, "sessions"},
		{"/settings/secrets", "/integrations?section=secrets", RouteOwnerSurface, "integrations"},
		{"/settings/plugins", "/integrations?section=plugins", RouteOwnerSurface, "integrations"},
		{"/settings/integrations", "/integrations?section=plugins", RouteOwnerSurface, "integrations"},
		{"/settings/prompts", "/settings/prompts", RouteOwnerSurface, "settings-prompts"},
		{"/settings/providers", "/settings/providers", RouteOwnerSurface, "settings-providers"},
		{"/settings/runners", "/settings/runners", RouteOwnerSurface, "settings-runners"},
		{"/settings/about", "/settings/about", RouteOwnerSurface, "settings-about"},
	}

	for _, tc := range cases {
		got, ok := m.Resolve(tc.raw)
		if !ok {
			t.Errorf("Resolve(%q) = false, want match", tc.raw)
			continue
		}
		if got.Path != tc.wantPath || got.Spec.Owner != tc.wantOwner || got.Spec.ID != tc.wantID {
			t.Errorf("Resolve(%q) = (%q, %q, %q), want (%q, %q, %q)",
				tc.raw, got.Path, got.Spec.Owner, got.Spec.ID, tc.wantPath, tc.wantOwner, tc.wantID)
		}
	}
}

func TestManifestRejectsInvalidPaths(t *testing.T) {
	t.Parallel()
	m := Manifest()

	for _, raw := range []string{
		"",
		"https://example.com/board",
		"//evil.example/board",
		"/b/default/s/0",
		"/b/default/s/abc",
		"/unknown/page",
	} {
		if _, ok := m.Resolve(raw); ok {
			t.Errorf("Resolve(%q) unexpectedly matched", raw)
		}
	}
}
