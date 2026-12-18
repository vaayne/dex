package app_test

import (
	"encoding/json/v2"
	"strings"
	"testing"
)

func TestUserManagesProvidersWithoutExposingKeys(t *testing.T) {
	t.Parallel()
	// Given a Bot with Main and a separate Chat.
	d := startDex(t, t.TempDir(), "")
	main := d.mainSession(t)
	chat := d.newSession(t).ID
	const original = "synthetic-provider-key-one"
	const replacement = "synthetic-provider-key-two"
	call := func(session int64, name string, args any) string {
		t.Helper()
		got := taskTool(t, d, session, name, args)
		for _, secret := range []string{original, replacement, `"apiKey"`} {
			if strings.Contains(got, secret) {
				t.Fatalf("%s exposed a credential field", name)
			}
		}
		return got
	}
	reject := func(session int64, name string, args any, want string) {
		t.Helper()
		got := call(session, name, args)
		if !strings.HasPrefix(got, "tool error:") || !strings.Contains(got, want) {
			t.Fatalf("%s: %s", name, got)
		}
	}
	config := map[string]any{
		"id": "gateway", "name": "Gateway", "api": "openai-completions",
		"baseUrl": "https://example.invalid/v1", "apiKey": original, "models": []string{"exact-model"},
		"modelConfigs": map[string]any{"exact-model": map[string]any{"contextWindow": 8000, "maxOutputTokens": 1000, "input": []string{"text"}}},
	}
	// When the Owner configures a provider in Main, reads can inspect it from Chat.
	reject(chat, "provider_create", config, "Main")
	reject(main, "provider_create", map[string]string{"id": "invalid", "api": "openai-completions", "baseUrl": "https://user:password@example.invalid"}, "base URL")
	for _, got := range []string{
		call(main, "provider_create", config),
		call(chat, "provider_get", map[string]string{"id": "gateway"}),
		call(chat, "provider_list", struct{}{}),
	} {
		for _, field := range []string{`"id":"gateway"`, `"name":"Gateway"`, `"api":"openai-completions"`, `"runnerId":""`, `"models":["exact-model"]`, `"modelConfigs":{"exact-model":`, `"hasApiKey":true`, `"availableModelIds":["exact-model"]`} {
			if !strings.Contains(got, field) {
				t.Fatalf("missing %s from %s", field, got)
			}
		}
	}
	reject(main, "provider_create", config, "already exists")
	reject(main, "provider_update", map[string]string{"id": "absent", "name": "Missing"}, "not found")
	reject(main, "provider_get", map[string]string{"id": "absent"}, "not found")
	reject(chat, "provider_update", map[string]string{"id": "gateway", "name": "Blocked"}, "Main")

	// Then updates keep the saved key until the Owner supplies a replacement.
	conn := sessionDB(t, d)
	for _, step := range []struct {
		args map[string]string
		key  string
	}{
		{map[string]string{"id": "gateway", "name": "Renamed"}, original},
		{map[string]string{"id": "gateway", "apiKey": replacement}, replacement},
	} {
		got := call(main, "provider_update", step.args)
		var view struct {
			Name      string `json:"name"`
			HasAPIKey bool   `json:"hasApiKey"`
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(got, "tool: ")), &view); err != nil || view.Name != "Renamed" || !view.HasAPIKey {
			t.Fatalf("update result: %s (%v)", got, err)
		}
		var stored string
		if err := conn.QueryRowContext(t.Context(), "SELECT api_key FROM providers WHERE id = 'gateway'").Scan(&stored); err != nil || stored != step.key {
			t.Fatalf("provider credential did not match the saved value: %v", err)
		}
	}
}
