package api

import (
	"encoding/json/v2"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestUserGrantsIndividualPluginToolsToABot(t *testing.T) {
	t.Parallel()
	doc := loadPluginContract(t)

	// Given a package, its manifest can declare EventSubscriptions, Tools, or both.
	tools := `{"config":{"schema":{"type":"object"},"secrets":["token"]},"fetch":{"origins":[{"origin":"https://api.example.com","methods":["GET"]}]},"definitions":[{"name":"lookup","description":"Look up an item.","parameters":{"type":"object"}}]}`
	manifest := doc.Components.Schemas["PluginManifest"].Value
	for _, scenario := range []struct {
		name, body string
		valid      bool
	}{
		{"tools only", `{"apiVersion":2,"name":"lookup","version":"1.0.0","tools":` + tools + `}`, true},
		{"old tool approval", `{"apiVersion":2,"name":"lookup","version":"1.0.0","tools":` + strings.Replace(tools, `"name":"lookup"`, `"name":"lookup","approval":"always"`, 1) + `}`, false},
		{"sources only", `{"apiVersion":2,"name":"feed","version":"1.0.0","events":{"config":{"schema":{"type":"object"},"secrets":[]},"poll":{"intervalSeconds":60}}}`, true},
		{"source without intake", `{"apiVersion":2,"name":"feed","version":"1.0.0","events":{"config":{"schema":{},"secrets":[]}}}`, false},
		{"no modules", `{"apiVersion":2,"name":"empty","version":"1.0.0"}`, false},
		{"empty tools", `{"apiVersion":2,"name":"empty","version":"1.0.0","tools":{"config":{"schema":{},"secrets":[]},"definitions":[]}}`, false},
		{"both modules", `{"apiVersion":2,"name":"feed","version":"1.0.0","events":{"config":{"schema":{},"secrets":["signature"]},"webhook":{"maxBody":1024}},"tools":` + tools + `}`, true},
		{"old package", `{"apiVersion":1,"name":"lookup","version":"1.0.0","config":{"schema":{},"secrets":[]},"trigger":{"objects":[],"events":{}}}`, false},
		{"old hooks", `{"apiVersion":2,"name":"lookup","version":"1.0.0","tools":` + tools + `,"hooks":["task.changed"]}`, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			checkPluginPayload(t, manifest, scenario.body, scenario.valid)
		})
	}

	// When the Owner chooses one tool for a Bot, the update identifies the exact tool.
	path := doc.Paths.Find("/api/bots/{botId}/integrations/plugin-tools")
	if path == nil || path.Put == nil {
		t.Fatal("Bot tool selection endpoint is missing")
	}
	selection := path.Put.RequestBody.Value.Content.Get("application/json").Schema.Value
	checkPluginPayload(t, selection, `{"tools":[{"plugin":"lookup","tool":"lookup"}]}`, true)
	checkPluginPayload(t, selection, `{"tools":[]}`, true)
	checkPluginPayload(t, selection, `{"plugins":["lookup"]}`, false)
	checkPluginPayload(t, selection, `{"tools":[{"plugin":"lookup"}]}`, false)
	catalog := path.Get.Responses.Status(200).Value.Content.Get("application/json").Schema.Value
	checkPluginPayload(t, catalog, `{"tools":[{"plugin":"lookup","tool":"lookup","description":"Look up an item.","enabled":true,"selected":true,"identity":"Shared account","permissions":{"secrets":["token"],"tools":["lookup"]}}]}`, true)
}

func TestUserInstallsAndTogglesAPluginDirectly(t *testing.T) {
	t.Parallel()
	doc := loadPluginContract(t)

	// When the Owner installs a package, the request only needs a package source.
	plugins := doc.Paths.Find("/api/settings/plugins")
	toggle := doc.Paths.Find("/api/settings/plugins/{name}/enabled")
	if plugins == nil || plugins.Post == nil || plugins.Get == nil || toggle == nil || toggle.Put == nil {
		t.Fatal("plugin install, list, or enable endpoint is missing")
	}
	install := plugins.Post.RequestBody.Value.Content.Get("application/json").Schema.Value
	checkPluginPayload(t, install, `{"builtin":"feed"}`, true)
	checkPluginPayload(t, install, `{"entry":"feed.ts","files":{"feed.ts":"export default {}"}}`, true)

	// Then one flag controls the installed plugin and reload errors appear in the list.
	enable := toggle.Put.RequestBody.Value.Content.Get("application/json").Schema.Value
	checkPluginPayload(t, enable, `{"enabled":false}`, true)
	checkPluginPayload(t, enable, `{}`, false)
	manifest := `{"apiVersion":2,"name":"feed","version":"1.0.0","events":{"config":{"schema":{},"secrets":[]},"poll":{"intervalSeconds":60}}}`
	installed := toggle.Put.Responses.Status(200).Value.Content.Get("application/json").Schema.Value
	checkPluginPayload(t, installed, `{"manifest":`+manifest+`,"enabled":false}`, true)
	checkPluginPayload(t, installed, `{"manifest":`+manifest+`}`, false)
	list := plugins.Get.Responses.Status(200).Value.Content.Get("application/json").Schema.Value
	checkPluginPayload(t, list, `{"available":true,"builtins":[],"installed":[],"reloads":[{"name":"feed","status":"error","files":["feed.ts"],"error":"invalid source"}]}`, true)
	reload := doc.Components.Schemas["PluginReloadStatus"].Value
	checkPluginPayload(t, reload, `{"name":"feed","status":"pending","files":["feed.ts"]}`, false)
	for _, path := range []string{
		"/api/settings/plugins/inspect",
		"/api/settings/plugins/{name}/approve",
		"/api/settings/plugins/{name}/modules/{module}/enabled",
	} {
		if doc.Paths.Value(path) != nil {
			t.Errorf("obsolete plugin endpoint still exists at %s", path)
		}
	}
}

func TestUserReadsEventDeliveriesAndOpensEventSession(t *testing.T) {
	t.Parallel()
	doc := loadPluginContract(t)

	// Given a Source subscription, the Owner can read history and enter its Event Session.
	subscriptions := doc.Paths.Find("/api/settings/events")
	source := doc.Paths.Find("/api/settings/events/{subscriptionId}")
	history := doc.Paths.Find("/api/settings/events/{subscriptionId}/deliveries")
	preferences := doc.Paths.Find("/api/settings/events/{subscriptionId}/preferences")
	session := doc.Paths.Find("/api/settings/events/{subscriptionId}/session")
	preview := doc.Paths.Find("/api/settings/events/{subscriptionId}/preview")
	if subscriptions == nil || subscriptions.Get == nil || subscriptions.Post == nil || source == nil || source.Get == nil ||
		history == nil || history.Get == nil || preferences == nil || preferences.Put == nil ||
		preview == nil || preview.Post == nil || session == nil || session.Get == nil {
		t.Fatal("Source subscription, history, preferences, or preview endpoint is missing")
	}
	list := subscriptions.Get.Responses.Status(200).Value.Content.Get("application/json").Schema.Value
	checkPluginPayload(t, list, `{"events":[]}`, true)
	checkPluginPayload(t, list, `{"sources":[]}`, false)
	if history.Get.OperationID != "listEventDeliveries" {
		t.Fatalf("unexpected delivery history operation %q", history.Get.OperationID)
	}
	created := subscriptions.Post.RequestBody.Value.Content.Get("application/json").Schema.Value
	checkPluginPayload(t, created, `{"plugin":"feed","botId":"dex","name":"News","enabled":true,"config":{"feed":"https://example.com/feed"}}`, true)
	details := source.Get.Responses.Status(200).Value.Content.Get("application/json").Schema.Value
	checkPluginPayload(t, details, `{"id":"news","plugin":"feed","botId":"dex","name":"News","enabled":true,"config":{},"processing":{"mode":"collect"},"sessionId":42,"configuredSecrets":[]}`, true)
	deleted := session.Get.Responses.Status(200).Value.Content.Get("application/json").Schema.Value
	checkPluginPayload(t, deleted, `{"botId":"dex","sessionId":42,"readOnly":true}`, true)
	eventPage := history.Get.Responses.Status(200).Value.Content.Get("application/json").Schema.Value
	checkPluginPayload(t, eventPage, `{"events":[{"id":"evt","namespace":"source:news","receiveSeq":12,"receivedAt":123456,"type":"post","changeKey":"new-post","objects":[],"occurredAt":123455,"url":"https://example.com/new"}],"nextBeforeSeq":12}`, true)

	// When a webhook sender delivers a Webhook, it uses the public Source route.
	hook := doc.Paths.Find("/hooks/events/{id}")
	if hook == nil || hook.Post == nil || hook.Post.Security == nil || len(*hook.Post.Security) != 0 ||
		hook.Post.Responses.Status(503) == nil {
		t.Fatal("public Source webhook or its overload response is missing")
	}
	if doc.Paths.Find("/api/bots/{botId}/integrations/plugins") != nil ||
		doc.Paths.Find("/api/settings/plugins/{name}/sources") != nil ||
		doc.Paths.Find("/hooks/{sourceId}") != nil ||
		doc.Paths.Find("/hooks/sources/{id}") != nil ||
		doc.Paths.Find("/api/settings/sources") != nil {
		t.Fatal("old plugin routes are present")
	}
}

func loadPluginContract(t *testing.T) *openapi3.T {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromFile("openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func checkPluginPayload(t *testing.T, schema *openapi3.Schema, body string, valid bool) {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(body), &value); err != nil {
		t.Fatal(err)
	}
	if err := schema.VisitJSON(value); (err == nil) != valid {
		t.Errorf("payload %s, expected valid=%t, validation error: %v", body, valid, err)
	}
}
