package app_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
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
		call(chat, "provider_list", struct{}{}),
	} {
		for _, field := range []string{`"id":"gateway"`, `"name":"Gateway"`, `"api":"openai-completions"`, `"runnerId":""`, `"hasApiKey":true`, `"modelCount":1`} {
			if !strings.Contains(got, field) {
				t.Fatalf("missing %s from %s", field, got)
			}
		}
		for _, field := range []string{`"models"`, `"modelConfigs"`, `"configuredModels"`, `"availableModelIds"`} {
			if strings.Contains(got, field) {
				t.Fatalf("summary contains %s: %s", field, got)
			}
		}
	}
	got := call(chat, "provider_get", map[string]string{"id": "gateway"})
	for _, field := range []string{`"configuredModels":["exact-model"]`, `"modelConfigs":{"exact-model":`, `"models":[{"id":"exact-model"`} {
		if !strings.Contains(got, field) {
			t.Fatalf("missing %s from %s", field, got)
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
			Name       string `json:"name"`
			HasAPIKey  bool   `json:"hasApiKey"`
			ModelCount int    `json:"modelCount"`
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(got, "tool: ")), &view); err != nil || view.Name != "Renamed" || !view.HasAPIKey || view.ModelCount != 1 || strings.Contains(got, `"models"`) {
			t.Fatalf("update result: %s (%v)", got, err)
		}
		var stored string
		if err := conn.QueryRowContext(t.Context(), "SELECT api_key FROM providers WHERE id = 'gateway'").Scan(&stored); err != nil || stored != step.key {
			t.Fatalf("provider credential did not match the saved value: %v", err)
		}
	}
}

func TestUserManagesProvidersWithBoundedModelSearch(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	main := d.mainSession(t)
	chat := d.newSession(t).ID
	type model struct {
		ID        string `json:"id"`
		Context   string `json:"context"`
		MaxOut    string `json:"maxOut"`
		Reasoning bool   `json:"reasoning"`
		Image     bool   `json:"image"`
	}
	type view struct {
		ID            string  `json:"id"`
		ModelCount    int     `json:"modelCount"`
		MatchedModels int     `json:"matchedModels"`
		Truncated     *bool   `json:"truncated"`
		Models        []model `json:"models"`
	}
	// Given two providers with matching models and models that fail one filter.
	for _, id := range []string{"east", "west"} {
		var models []string
		configs := map[string]any{}
		for i := range 12 {
			name := fmt.Sprintf("vision-%02d", i)
			models = append(models, name)
			configs[name] = map[string]any{
				"contextWindow": 256000, "maxOutputTokens": 16000, "reasoning": true,
				"input": []string{"text", "image"},
			}
		}
		for name, cfg := range map[string]any{
			"vision-text":  map[string]any{"contextWindow": 8000, "maxOutputTokens": 1000, "reasoning": true, "input": []string{"text"}},
			"vision-image": map[string]any{"contextWindow": 8000, "maxOutputTokens": 1000, "input": []string{"text", "image"}},
			"other-vision": configs["vision-00"],
		} {
			models = append(models, name)
			configs[name] = cfg
		}
		var created view
		taskToolJSON(t, d, main, "provider_create", map[string]any{
			"id": id, "api": "openai-completions", "baseUrl": "https://example.invalid/v1",
			"models": models, "modelConfigs": configs, "apiKey": "synthetic-catalog-key",
		}, &created)
		if created.ModelCount != 15 || created.Models != nil {
			t.Fatalf("create summary: %+v", created)
		}
	}

	// When Chat filters the catalog, each matching provider limits its result.
	var list struct {
		Providers []view `json:"providers"`
	}
	taskToolJSON(t, d, chat, "provider_list", map[string]any{
		"query": "VISION-", "reasoning": true, "image": true,
	}, &list)
	if len(list.Providers) != 2 || list.Providers[0].ID != "east" || list.Providers[1].ID != "west" {
		t.Fatalf("filtered providers: %+v", list.Providers)
	}
	for _, got := range list.Providers {
		if got.ModelCount != 15 || got.MatchedModels != 12 || len(got.Models) != 10 || got.Truncated == nil || !*got.Truncated {
			t.Fatalf("filtered list: %+v", got)
		}
	}
	taskToolJSON(t, d, chat, "provider_list", map[string]any{"reasoning": true, "image": false, "limit": 1}, &list)
	if len(list.Providers) != 2 {
		t.Fatalf("text-only reasoning providers: %+v", list.Providers)
	}
	for _, got := range list.Providers {
		if got.MatchedModels != 1 || len(got.Models) != 1 || got.Models[0].ID != "vision-text" {
			t.Fatalf("text-only reasoning filter: %+v", got)
		}
	}

	// Then a provider detail shows bounded capabilities and supports exact ID lookup.
	var detail view
	taskToolJSON(t, d, chat, "provider_get", map[string]string{"id": "east"}, &detail)
	if detail.ModelCount != 15 || detail.MatchedModels != 15 || len(detail.Models) != 10 || detail.Truncated == nil || !*detail.Truncated {
		t.Fatalf("provider detail: %+v", detail)
	}
	taskToolJSON(t, d, chat, "provider_get", map[string]string{"id": "east", "query": "VISION-11"}, &detail)
	want := model{ID: "vision-11", Context: "256k", MaxOut: "16k", Reasoning: true, Image: true}
	if detail.ModelCount != 15 || detail.MatchedModels != 1 || detail.Truncated == nil || *detail.Truncated || len(detail.Models) != 1 || detail.Models[0] != want {
		t.Fatalf("model lookup: %+v, want %+v", detail, want)
	}
}

func TestUserUpdatesMigratedProviderWithoutInheritingItsOldRoute(t *testing.T) {
	t.Parallel()
	// Given a migrated router with an enabled non-Claude model.
	type request struct{ path, authorization string }
	received := make(chan request, 4)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- request{r.URL.Path, r.Header.Get("Authorization")}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer endpoint.Close()
	dir := t.TempDir()
	conn, err := db.Open(t.Context(), filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.ExecContext(t.Context(), `INSERT INTO providers
 (id,name,api,base_url,api_key,models,created_at,directory_id,legacy_route)
 VALUES ('openrouter','Router','anthropic-messages',?,'fake-legacy-router','openai/router-model',1,'openrouter','openrouter')`, endpoint.URL+"/old")
	closeErr := conn.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("save fixture: %v %v", err, closeErr)
	}
	d := startDex(t, dir, "")
	main := d.mainSession(t)
	update := func(fields map[string]string) string {
		t.Helper()
		fields["id"] = "openrouter"
		return taskTool(t, d, main, "provider_update", fields)
	}
	checkRequest := func(want request) {
		t.Helper()
		d.must(t, http.MethodPut, "/api/bots/default", map[string]string{
			"name": "Dex", "provider": "openrouter", "modelId": "openai/router-model", "thinkingLevel": "off",
		}, nil)
		d.newSessionWithMessage(t, "Verify the provider route")
		select {
		case got := <-received:
			if got != want {
				t.Errorf("wrong path or credential for %s", got.path)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("configured provider did not receive a request")
		}
	}

	// A name change keeps the key and the historical model-specific route.
	if got := update(map[string]string{"name": "Renamed Router"}); !strings.Contains(got, `"name":"Renamed Router"`) {
		t.Fatalf("rename: %s", got)
	}
	checkRequest(request{"/old/v1/chat/completions", "Bearer fake-legacy-router"})

	// A changed target needs a valid address and a freshly entered key.
	for _, scenario := range []struct {
		fields map[string]string
		want   string
	}{
		{map[string]string{"baseUrl": endpoint.URL + "/new", "api": "openai-responses"}, "enter a new API key"},
		{map[string]string{"baseUrl": endpoint.URL + "/new?invalid=query", "apiKey": "fake-replacement"}, "base URL"},
	} {
		if got := update(scenario.fields); !strings.HasPrefix(got, "tool error:") || !strings.Contains(got, scenario.want) {
			t.Fatalf("changed connection should fail with %q: %s", scenario.want, got)
		}
	}
	if got := update(map[string]string{"baseUrl": endpoint.URL + "/new", "api": "openai-responses", "apiKey": "fake-replacement"}); !strings.HasPrefix(got, "tool: ") {
		t.Fatalf("replace connection: %s", got)
	}

	// Then the configured protocol sends to the new endpoint without the old route rewrite.
	checkRequest(request{"/new/responses", "Bearer fake-replacement"})
	var legacyRoute string
	if err := sessionDB(t, d).QueryRowContext(t.Context(), "SELECT legacy_route FROM providers WHERE id = 'openrouter'").Scan(&legacyRoute); err != nil || legacyRoute != "" {
		t.Fatalf("the updated provider still has a legacy route: %q, %v", legacyRoute, err)
	}
}
