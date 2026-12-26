package app_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
)

func TestUserSelectsModelsFromOneEntryPerRuntimeGroup(t *testing.T) {
	t.Parallel()
	// Given a group with one shared model and a model that only its second account offers.
	d := startDex(t, t.TempDir(), "")
	d.app.SetDexOARScript(writeTestDexOAR(t, strings.NewReplacer(
		`{ id: "default" }`, `{ id: "default", effortLevels: ["high"] }`,
		`{ id: "model-a" }`, `{ id: "model-a", effortLevels: ["high"] }`,
	).Replace(dexoarFixtureScript)))
	const a, b, c = "group-a", "group-b", "outside"
	for id, models := range map[string][]string{
		a: {"default"}, b: nil, c: {"default"},
	} {
		d.must(t, http.MethodPut, "/api/settings/providers/"+id, map[string]any{
			"api": "oar", "args": "demo", "models": models,
		}, nil)
	}
	setTestGroup(t, d, 95, a, b)
	list := func(path string) []api.Model {
		t.Helper()
		var out api.ModelList
		d.must(t, http.MethodGet, path, nil, &out)
		return out.Models
	}
	has := func(models []api.Model, provider, id string) bool {
		return slices.ContainsFunc(models, func(m api.Model) bool { return m.Provider == provider && m.Id == id })
	}
	// When the user lists choices, each model appears once for the group.
	models := list("/api/models")
	if !has(models, a, "default") || !has(models, a, "model-a") || has(models, b, "default") ||
		!has(models, c, "default") || !has(models, "faux", "echo") {
		t.Fatalf("want merged models under %s, plus ungrouped models: %+v", a, models)
	}

	// Agent tools use the same choices and expose individual accounts when requested.
	chat := d.newSession(t).ID
	type providerView struct {
		ID           string `json:"id"`
		GroupRuntime string `json:"groupRuntime"`
		Models       []struct {
			ID string `json:"id"`
		} `json:"models"`
	}
	var providers struct {
		Providers []providerView `json:"providers"`
	}
	taskToolJSON(t, d, chat, "provider_list", map[string]any{"query": "default"}, &providers)
	if len(providers.Providers) != 2 || !slices.ContainsFunc(providers.Providers, func(p providerView) bool {
		return p.ID == a && p.GroupRuntime == "demo"
	}) || !slices.ContainsFunc(providers.Providers, func(p providerView) bool { return p.ID == c }) {
		t.Fatalf("want group and ungrouped account, got %+v", providers)
	}
	var detail providerView
	taskToolJSON(t, d, chat, "provider_get", map[string]any{"id": a, "query": "model-a"}, &detail)
	if len(detail.Models) != 1 || detail.Models[0].ID != "model-a" {
		t.Fatalf("want group-only match, got %+v", detail)
	}
	taskToolJSON(t, d, chat, "provider_list", map[string]any{"account": true}, &providers)
	if len(providers.Providers) != 3 {
		t.Fatalf("want all accounts, got %+v", providers)
	}

	// Selecting the group saves a real provider for the model and effort.
	var child childRef
	taskToolJSON(t, d, chat, "session_new", map[string]string{
		"provider": a, "modelId": "model-a", "thinkingLevel": "high", "message": "group child", "title": "Grouped child",
	}, &child)
	childID := child.conversation(t)
	d.watch(t, childID).until(t, "answer from the grouped model", answeredWith("new: "))
	var sess api.Session
	d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", childID), nil, &sess)
	if sess.Settings.Provider != b || sess.Settings.ThinkingLevel != "high" {
		t.Fatalf("child settings = %+v, want %s/high", sess.Settings, b)
	}
	var updated struct {
		Provider string `json:"provider"`
	}
	taskToolJSON(t, d, chat, "session_update", map[string]string{
		"session": child.ID, "provider": a, "modelId": "model-a", "thinkingLevel": "high",
	}, &updated)
	if updated.Provider != b {
		t.Fatalf("updated child provider = %s, want %s", updated.Provider, b)
	}
	sessionPath := fmt.Sprintf("/api/bots/default/sessions/%d/settings", chat)
	d.must(t, http.MethodPut, sessionPath, map[string]string{"provider": a, "modelId": "default", "thinkingLevel": "high"}, &sess)
	if sess.Settings.Provider != b {
		t.Fatalf("saved Session settings = %+v, want %s", sess.Settings, b)
	}
	var bot api.Bot
	input := map[string]string{"name": "Dex", "provider": a, "modelId": "model-a", "fallbackProvider": a, "fallbackModelId": "model-a"}
	d.must(t, http.MethodPut, "/api/bots/default", input, nil)
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	if bot.Provider != b || bot.FallbackProvider != b {
		t.Fatalf("saved Bot primary/fallback = %s/%s, want %s", bot.Provider, bot.FallbackProvider, b)
	}
	// A group order change affects the next choice and keeps existing references readable.
	setTestGroup(t, d, 95, b, a)
	if !has(list("/api/models"), b, "default") {
		t.Fatal("reordered group must use its first member")
	}
	input["provider"], input["modelId"] = b, "default"
	d.must(t, http.MethodPut, "/api/bots/default", input, nil)
	setTestGroup(t, d, 95, a, b)
	input["name"] = "Renamed"
	d.must(t, http.MethodPut, "/api/bots/default", input, nil)
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	if bot.Provider != b {
		t.Fatalf("renaming the Bot changed the saved provider to %s, want %s", bot.Provider, b)
	}
	if !has(list("/api/models?excludeProvider=group-a"), b, "default") {
		t.Fatal("removing the first account must leave the other account selectable")
	}
	d.must(t, http.MethodPut, "/api/settings/provider-groups", []any{}, nil, http.StatusNoContent)
	models = list("/api/models")
	if !has(models, a, "default") || !has(models, b, "model-a") {
		t.Fatal("ungrouping must expose both accounts")
	}
}
