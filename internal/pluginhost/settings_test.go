package pluginhost

import (
	"slices"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
)

func TestUserRestoresPluginDeclarationsWithoutRestoringRevokedAccess(t *testing.T) {
	t.Parallel()
	for _, shared := range []bool{false, true} {
		name := "individual"
		if shared {
			name = "shared"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkRestoredAccess(t, shared)
		})
	}
}

func checkRestoredAccess(t *testing.T, shared bool) {
	t.Helper()
	h := newPollHost(t)
	ctx := t.Context()

	// Given two granted tools and two configured credentials per module.
	const original = `{
	  "apiVersion":2,"name":"feed","version":"2",
	  "events":{"config":{"schema":{},"secrets":["token","keep"]},"poll":{"intervalSeconds":60}},
	  "tools":{"config":{"schema":{},"secrets":["token","keep"]},"definitions":[
	    {"name":"keep","description":"Keep this tool","parameters":{"type":"object"}},
	    {"name":"remove","description":"Remove this tool","parameters":{"type":"object"}}
	  ]}
	}`
	const reduced = `{
	  "apiVersion":2,"name":"feed","version":"3",
	  "events":{"config":{"schema":{},"secrets":["keep"]},"poll":{"intervalSeconds":60}},
	  "tools":{"config":{"schema":{},"secrets":["keep"]},"definitions":[
	    {"name":"keep","description":"Keep this tool","parameters":{"type":"object"}}
	  ]}
	}`
	const script = `globalThis.dexPlugin = {
	  poll() { return {events: []}; },
	  tools: {keep() { return {content: "keep"}; }, remove() { return {content: "remove"}; }}
	};`
	h.install(original, script)
	if shared {
		h.must(h.SetPluginToolScope(ctx, api.SetPluginToolScopeRequestObject{Name: "feed", Body: &api.PluginToolScopeUpdate{ExpectedTools: []string{"keep", "remove"}, Shared: true}}))
	} else {
		h.must(h.SetBotPluginTools(ctx, api.SetBotPluginToolsRequestObject{
			BotId: "default",
			Body:  &api.BotPluginToolSelection{Tools: []api.BotPluginToolRef{{Plugin: "feed", Tool: "keep"}, {Plugin: "feed", Tool: "remove"}}},
		}))
	}
	h.must(h.SetPluginToolsConfig(ctx, api.SetPluginToolsConfigRequestObject{
		Name: "feed", Body: &api.PluginConfig{"identity": "keep-config"},
	}))
	for _, name := range []string{"keep", "token"} {
		h.must(h.SetPluginToolsSecret(ctx, api.SetPluginToolsSecretRequestObject{
			Name: "feed", Secret: name, Body: &api.PluginSecretInput{Value: new("test-tools-value")},
		}))
	}
	h.must(h.SetEventSubscriptionSecret(ctx, api.SetEventSubscriptionSecretRequestObject{
		SubscriptionId: h.source.Id, Secret: "keep", Body: &api.PluginSecretInput{Value: new("test-source-value")},
	}))

	h.must(nil, h.StartSources(ctx))
	if _, err := h.conn.ExecContext(ctx, `
		CREATE TRIGGER reject_tools_credential_update BEFORE UPDATE ON vault_entries
		WHEN OLD.name = 'plugin-tools/feed'
		BEGIN SELECT RAISE(ABORT, 'reject Tools credential update'); END
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.InstallPlugin(ctx, pluginInstall(reduced, script)); err == nil {
		t.Fatal("activation succeeded after credential cleanup failed")
	}
	catalog, err := h.Catalog(ctx)
	if err != nil || len(catalog.Installed) != 1 || catalog.Installed[0].Manifest.Version != "2" {
		t.Fatalf("failed cleanup replaced the active version: %+v, %v", catalog.Installed, err)
	}
	if file, err := h.ReadSourceFile(ctx, "feed/index.js"); err != nil || file.Content != sourceFixture(original, script)["index.js"] {
		t.Fatalf("failed cleanup replaced the installed source: %v", err)
	}
	listBeforeRetry, err := h.ListBotPluginTools(ctx, api.ListBotPluginToolsRequestObject{BotId: "default"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listBeforeRetry.(api.ListBotPluginTools200JSONResponse).Tools {
		if !tool.Selected {
			t.Errorf("failed cleanup removed the grant for %s", tool.Tool)
		}
	}
	if _, err := h.conn.ExecContext(ctx, "DROP TRIGGER reject_tools_credential_update"); err != nil {
		t.Fatal(err)
	}

	// When a hot reload removes the declarations and a later upload restores them.
	if status, err := h.WriteSourceFile(ctx, "feed/index.js", sourceFixture(reduced, script)["index.js"]); err != nil || status.Status != "active" {
		t.Fatalf("reload reduced declarations: %+v, %v", status, err)
	}
	h.install(strings.Replace(original, `"version":"2"`, `"version":"4"`, 1), script)

	// Then only the grants and credentials that stayed declared remain configured.
	list, err := h.ListBotPluginTools(ctx, api.ListBotPluginToolsRequestObject{BotId: "default"})
	if err != nil {
		t.Fatal(err)
	}
	var selected []string
	for _, tool := range list.(api.ListBotPluginTools200JSONResponse).Tools {
		if tool.Selected {
			selected = append(selected, tool.Tool)
		}
	}
	if !slices.Equal(selected, []string{"keep"}) {
		t.Errorf("selected tools after restoring declarations = %v, want [keep]", selected)
	}
	catalog, err = h.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	installed := catalog.Installed[0]
	if !installed.Enabled || installed.Tools.Config["identity"] != "keep-config" {
		t.Errorf("plugin settings changed: %+v", installed)
	}
	if got := installed.Tools.ConfiguredSecrets; !slices.Equal(got, []string{"keep"}) {
		t.Errorf("configured Tools credentials = %v, want [keep]", got)
	}
	source, err := h.EventSubscription(ctx, h.source.Id)
	if err != nil {
		t.Fatal(err)
	}
	if got := source.ConfiguredSecrets; !slices.Equal(got, []string{"keep"}) {
		t.Errorf("configured Source credentials = %v, want [keep]", got)
	}
}
