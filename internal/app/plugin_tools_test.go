package app_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
)

const pluginToolsPath = "/api/bots/default/integrations/plugin-tools"

const notesToolsManifest = `{
  "apiVersion":2,"name":"notes","version":"1",
  "tools":{
    "config":{"schema":{"type":"object","properties":{"label":{"type":"string"}}},"secrets":[]},
    "definitions":[
      {"name":"read","description":"Read a note.","parameters":{"type":"object","required":["id"],"properties":{"id":{"type":"string"}},"additionalProperties":false}},
      {"name":"list","description":"List notes.","parameters":{"type":"object","additionalProperties":false}}
    ]
  }
}`
const notesToolsScript = `globalThis.dexPlugin = { tools: {
  read(r) {
    if ("subscriptionId" in r || "links" in r || "secrets" in r) throw Error("unexpected request fields");
    return {content: "note " + r.args.id + " " + r.config.label};
  },
  list() { return {content: "notes list"}; }
} };`

func installToolOnlyPlugin(t *testing.T, d *dex) {
	t.Helper()
	installPluginFixture(t, d, notesToolsManifest, notesToolsScript)
	d.must(t, http.MethodPut, pluginSettings+"/notes/tools/config", api.PluginConfig{"label": "shared"}, nil, http.StatusOK)
}

func installPluginFixture(t *testing.T, d *dex, manifest, script string) {
	t.Helper()
	files := pluginSourceFixture(manifest, script)
	var installed api.InstalledPlugin
	d.must(t, http.MethodPost, pluginSettings, api.PluginPackageInput{Entry: new("index.js"), Files: &files}, &installed)
	d.must(t, http.MethodPut, pluginSettings+"/"+installed.Manifest.Name+"/enabled", api.PluginEnableInput{Enabled: true}, nil)
}

func selectPluginTools(t *testing.T, d *dex, refs []api.BotPluginToolRef) api.BotPluginToolList {
	t.Helper()
	var list api.BotPluginToolList
	d.must(t, http.MethodPut, pluginToolsPath, api.BotPluginToolSelection{Tools: refs}, &list)
	return list
}

func waitToolReload(t *testing.T, d *dex) {
	t.Helper()
	eventually(t, "the Bot reloads its tools", func() (bool, any) {
		var info struct {
			ReloadPending bool `json:"reloadPending"`
		}
		d.must(t, http.MethodGet, "/api/bots/default/integrations", nil, &info)
		return !info.ReloadPending, info
	})
}

func waitAnswer(t *testing.T, d *dex, request string) string {
	t.Helper()
	conn := sessionDB(t, d)
	var status, answer string
	eventually(t, "answer to "+request, func() (bool, any) {
		err := conn.QueryRowContext(t.Context(), "SELECT status, answer FROM submissions WHERE id = ?", request).Scan(&status, &answer)
		return err == nil && status == "done", fmt.Sprintf("status=%s answer=%s err=%v", status, answer, err)
	})
	return answer
}

func TestUserCallsAnIndividuallyGrantedToolWithoutASource(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	session := d.mainSession(t)
	// Given an installed Tools module with no event subscriptions and two tools.
	installToolOnlyPlugin(t, d)
	args := map[string]string{"id": "42"}
	if got := taskTool(t, d, session, "notes_read", args); !strings.HasPrefix(got, "tool error:") {
		t.Fatalf("the tool ran without a grant: %q", got)
	}

	// When the Owner grants one of the tools.
	choice := selectPluginTools(t, d, []api.BotPluginToolRef{{Plugin: "notes", Tool: "read"}})
	if len(choice.Tools) != 2 || !choice.Tools[0].Selected || choice.Tools[1].Selected {
		t.Fatalf("expected the grant for read only: %+v", choice)
	}
	waitToolReload(t, d)

	// Then native discovery can call it directly or from code mode.
	if got := taskTool(t, d, session, "notes_read", args); got != "tool: note 42 shared" {
		t.Fatalf("native tool: %q", got)
	}
	code := `return await tools.notes_read({id: "43"});`
	if got := taskTool(t, d, session, "codemode", map[string]string{"code": code}); !strings.HasPrefix(got, "tool:") || !strings.Contains(got, "note 43 shared") {
		t.Fatalf("nested native tool: %q", got)
	}
	if got := taskTool(t, d, session, "notes_list", map[string]any{}); !strings.HasPrefix(got, "tool error:") {
		t.Fatalf("the other tool ran without a grant: %q", got)
	}
}

func TestUserEditsOtherGrantsWhileOnePluginIsOff(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	installPluginFixture(t, d, notesToolsManifest, notesToolsScript)
	installPluginFixture(t, d, strings.Replace(notesToolsManifest, "notes", "books", 1), notesToolsScript)

	// Given two grants, one of which is temporarily unavailable.
	read := api.BotPluginToolRef{Plugin: "notes", Tool: "read"}
	selectPluginTools(t, d, []api.BotPluginToolRef{read, {Plugin: "books", Tool: "read"}})
	d.must(t, http.MethodPut, pluginSettings+"/notes/enabled", api.PluginEnableInput{Enabled: false}, nil, http.StatusOK)

	// The Owner can revoke the other grant without losing the disabled selection.
	list := selectPluginTools(t, d, []api.BotPluginToolRef{read})
	if len(list.Tools) != 4 {
		t.Fatalf("expected four tool choices, got %d", len(list.Tools))
	}
	for _, item := range list.Tools {
		want := item.Plugin == read.Plugin && item.Tool == read.Tool
		if item.Selected != want || (want && item.Enabled) {
			t.Fatalf("unexpected tool after revocation: %+v", item)
		}
	}

	// Once removed, the grant cannot be restored while the plugin is off.
	selectPluginTools(t, d, []api.BotPluginToolRef{})
	d.must(t, http.MethodPut, pluginToolsPath, api.BotPluginToolSelection{
		Tools: []api.BotPluginToolRef{read},
	}, nil, http.StatusBadRequest)
}

func TestUserTogglesEventsAndToolsTogetherAndKeepsGrants(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "tool")
	id := d.mainSession(t)
	manifest := strings.Replace(notesToolsManifest, `"tools":{`, `"events":{
		"config":{"schema":{"type":"object"},"secrets":[]},"webhook":{"maxBody":1024}
	},"tools":{`, 1)
	script := strings.Replace(notesToolsScript, `{ tools:`, `{
		webhook(req) { return {response:{status:204}, events:req.bodyBase64 ? [{
          type:"note.created", changeKey:"note-1", objects:[{type:"note", key:"1"}],
          title:"New note", occurredAt:"2026-11-21T03:00:00Z"
        }] : []}; },
		tools:`, 1)

	// Given a dual-module package with an active subscription and a granted tool.
	installPluginFixture(t, d, manifest, script)
	setEnabled := func(enabled bool) {
		t.Helper()
		d.must(t, http.MethodPut, pluginSettings+"/notes/enabled", api.PluginEnableInput{Enabled: enabled}, nil, http.StatusOK)
	}
	var source api.EventSubscription
	d.must(t, http.MethodPost, "/api/settings/events", api.CreateEventSubscriptionInput{
		Name: "Notes", Plugin: "notes", BotId: "default", Config: api.PluginConfig{}, Enabled: true,
	}, &source, http.StatusCreated)
	var initial api.BotPluginToolList
	d.must(t, http.MethodGet, pluginToolsPath, nil, &initial)
	if len(initial.Tools) != 2 || initial.Tools[0].Selected || initial.Tools[1].Selected {
		t.Fatalf("Event granted tools: %+v", initial)
	}
	if source.HookPath == nil {
		t.Fatal("missing webhook path")
	}
	selectPluginTools(t, d, []api.BotPluginToolRef{{Plugin: "notes", Tool: "list"}})
	waitToolReload(t, d)
	if got := taskTurn(t, d, id, `notes_list {}`); got != "tool: notes list" {
		t.Fatalf("tool before toggling the plugin: %q", got)
	}
	pluginRequest(t, d, http.MethodPost, *source.HookPath, "", nil, nil, http.StatusNoContent)

	// When the Owner toggles the plugin, its webhook and tool follow the same setting.
	// The Bot can call the tool again with its existing grant after re-enabling.
	for _, enabled := range []bool{false, true} {
		setEnabled(enabled)
		want := http.StatusNotFound
		if enabled {
			want = http.StatusNoContent
		}
		pluginRequest(t, d, http.MethodPost, *source.HookPath, "", nil, nil, want)
		waitToolReload(t, d)
		got := taskTurn(t, d, id, `notes_list {}`)
		if enabled && got != "tool: notes list" || !enabled && !strings.HasPrefix(got, "tool error:") {
			t.Fatalf("tool with plugin enabled=%t: %q", enabled, got)
		}
	}
	var other apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Other", "provider": "faux", "modelId": "tool"}, &other, http.StatusCreated)
	d.must(t, http.MethodPut, pluginSettings+"/notes/tools/scope", api.PluginToolScopeUpdate{ExpectedTools: []string{"read", "list"}, Shared: true}, nil)
	var shared api.BotPluginToolList
	d.must(t, http.MethodGet, "/api/bots/"+other.ID+"/integrations/plugin-tools", nil, &shared)
	if len(shared.Tools) != 2 || !shared.Tools[0].Selected || !shared.Tools[1].Selected {
		t.Fatal(shared)
	}
	// Then the shared tools leave the subscription and its delivery with the original Bot.
	pluginRequest(t, d, http.MethodPost, *source.HookPath, "", "note", nil, http.StatusNoContent)
	conn := controlWriteDB(t, dir)
	if count(t, conn, "SELECT count(*) FROM events") != 1 || count(t, conn, "SELECT count(*) FROM events e JOIN event_subscriptions s ON s.id=e.subscription_id WHERE s.id=? AND s.bot_id='default'", source.Id) != 1 {
		t.Fatal("expected exactly one event for default")
	}
	d.must(t, http.MethodDelete, "/api/settings/events/"+source.Id, nil, nil, http.StatusNoContent)
	pluginRequest(t, d, http.MethodPost, *source.HookPath, "", nil, nil, http.StatusNotFound)
	waitToolReload(t, d)
	if got := taskTurn(t, d, id, "notes_list {}"); got != "tool: notes list" {
		t.Fatalf("tool after unsubscribe: %q", got)
	}
}

func TestUserToolUsesItsOwnCredentialForDeclaredMethods(t *testing.T) {
	t.Parallel()
	const toolSecret = "synthetic-tools-credential"
	const sourceSecret = "synthetic-sources-credential"
	const manifest = `{
	  "apiVersion":2,"name":"fixture","version":"1",
	  "events":{"config":{"schema":{},"secrets":["token"]},"webhook":{"maxBody":1024}},
	  "tools":{
	    "config":{"schema":{},"secrets":["token"]},
	    "fetch":{"origins":[{"origin":"https://api.github.com","methods":["GET","POST"]}]},
	    "definitions":[{"name":"fetch","description":"Read from the fixture.",
	      "parameters":{"type":"object","properties":{"method":{"enum":["GET","POST","DELETE"]}},"required":["method"],"additionalProperties":false}}]
	  }
	}`
	const script = `globalThis.dexPlugin = {
	  webhook() { return {status:204,events:[]}; },
	  tools: {async fetch(r) {
	    if (r.credentials.token !== "token") throw Error("expected a credential handle");
	    const res = await dex.fetch({url:"https://api.github.com/fixture",credential:r.credentials.token,method:r.args.method});
	    return {content: "reflected=" + res.body};
	  }}
	};`
	var requests atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if (r.Method != http.MethodGet && r.Method != http.MethodPost) || r.Header.Get("Authorization") != "Bearer "+toolSecret {
			t.Error("unexpected upstream method or credential")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(toolSecret))
	}))
	t.Cleanup(upstream.Close)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), PluginHTTPClient: githubAPIClient(t, upstream)})

	// Given one package with independent Tools and event subscriptions credentials of the same name.
	installPluginFixture(t, d, manifest, script)
	var source api.EventSubscription
	d.must(t, http.MethodPost, "/api/settings/events", api.CreateEventSubscriptionInput{
		Name: "Fixture", Plugin: "fixture", BotId: "default", Config: api.PluginConfig{}, Enabled: true,
	}, &source, http.StatusCreated)
	d.must(t, http.MethodPut, "/api/settings/events/"+source.Id+"/secrets/token", map[string]string{"value": sourceSecret}, nil, http.StatusNoContent)
	d.must(t, http.MethodPut, pluginSettings+"/fixture/tools/secrets/token", map[string]string{"value": toolSecret}, nil, http.StatusNoContent)
	selectPluginTools(t, d, []api.BotPluginToolRef{{Plugin: "fixture", Tool: "fetch"}})
	waitToolReload(t, d)

	// The host injects the Tools credential and filters its reflection for each declared method.
	id := d.mainSession(t)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if got := taskTool(t, d, id, "fixture_fetch", map[string]string{"method": method}); got != "tool: reflected=[secret]" {
			t.Fatalf("%s: unexpected result %q", method, got)
		}
	}
	// The grant limits requests to the declared methods.
	if got := taskTool(t, d, id, "fixture_fetch", map[string]string{"method": http.MethodDelete}); !strings.HasPrefix(got, "tool error:") {
		t.Fatalf("undeclared method: %q", got)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("expected two upstream requests, got %d", got)
	}
}

func TestUserStopsAnActivePluginCall(t *testing.T) {
	t.Parallel()
	const manifest = `{
	  "apiVersion":2,"name":"fixture","version":"1",
	  "tools":{
	    "config":{"schema":{},"secrets":[]},
	    "fetch":{"origins":[{"origin":"https://api.github.com","methods":["GET"]}]},
	    "definitions":[{"name":"fetch","description":"Read from the fixture.",
	      "parameters":{"type":"object","additionalProperties":false}}]
	  }
	}`
	const script = `globalThis.dexPlugin = {tools: {async fetch() {
	  await dex.fetch({url:"https://api.github.com/fixture"}); return {content: "done"};
	}}};`
	var requests atomic.Int32
	started, cancelled := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if requests.Add(1) != 1 {
			t.Error("Dex sent the interrupted request again")
			return
		}
		close(started)
		<-r.Context().Done()
		close(cancelled)
	}))
	t.Cleanup(upstream.Close)
	client := githubAPIClient(t, upstream)
	client.Timeout = 0 // The Stop action must cancel the request.
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), PluginHTTPClient: client})

	// Given an active native call that has already reached its upstream.
	installPluginFixture(t, d, manifest, script)
	selectPluginTools(t, d, []api.BotPluginToolRef{{Plugin: "fixture", Tool: "fetch"}})
	waitToolReload(t, d)
	d.setModel(t, "tool")
	id := d.newSession(t).ID
	request := d.send(t, id, "fixture_fetch {}")
	select {
	case <-started:
	case <-time.After(45 * time.Second):
		var status, answer string
		err := sessionDB(t, d).QueryRowContext(t.Context(), "SELECT status, COALESCE(answer, '') FROM submissions WHERE id = ?", request).Scan(&status, &answer)
		t.Fatalf("upstream request did not start: %s %q (%v)", status, answer, err)
	}

	// When the user stops the native run, cancellation reaches the HTTP request.
	d.must(t, http.MethodPost, sessionPath(id, "abort"), nil, nil)
	select {
	case <-cancelled:
	case <-time.After(20 * time.Second):
		t.Fatal("the upstream request was not canceled")
	}

}

func TestUserCannotReceiveStaleToolOutputAfterReloadOrRevocation(t *testing.T) {
	t.Parallel()
	for _, revoke := range []bool{false, true} {
		t.Run(fmt.Sprintf("revoke=%t", revoke), func(t *testing.T) {
			const manifest = `{
			  "apiVersion":2,"name":"fixture","version":"1",
			  "tools":{
			    "config":{"schema":{},"secrets":[]},
			    "fetch":{"origins":[{"origin":"https://api.github.com","methods":["GET"]}]},
			    "definitions":[{"name":"fetch","description":"Read from the fixture.",
			      "parameters":{"type":"object","additionalProperties":false}}]
			  }
			}`
			const script = `globalThis.dexPlugin = {tools: {async fetch() {
			  await dex.fetch({url:"https://api.github.com/fixture"}); return {content: "old code"};
			}}};`
			started, release := make(chan struct{}), make(chan struct{}, 1)
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(started)
				select {
				case <-release:
					w.WriteHeader(http.StatusOK)
				case <-r.Context().Done():
				}
			}))
			t.Cleanup(upstream.Close)
			defer close(release)
			d := startDexWith(t, app.Config{DataDir: t.TempDir(), PluginHTTPClient: githubAPIClient(t, upstream)})
			installPluginFixture(t, d, manifest, script)
			ref := []api.BotPluginToolRef{{Plugin: "fixture", Tool: "fetch"}}
			selectPluginTools(t, d, ref)
			waitToolReload(t, d)
			d.setModel(t, "tool")
			id := d.newSession(t).ID
			request := d.send(t, id, "fixture_fetch {}")
			select {
			case <-started:
			case <-time.After(20 * time.Second):
				t.Fatal("the old tool did not reach the upstream")
			}

			if revoke {
				selectPluginTools(t, d, []api.BotPluginToolRef{})
			} else {
				files := pluginSourceFixture(manifest, strings.Replace(script, "old code", "new code", 1))
				d.must(t, http.MethodPost, pluginSettings, api.PluginPackageInput{
					Entry: new("index.js"), Files: &files,
				}, nil, http.StatusOK)
			}
			release <- struct{}{}
			result := waitAnswer(t, d, request)
			if !strings.Contains(result, "changed during the call") || strings.Contains(result, "old code") {
				t.Fatalf("the running tool returned stale output: %s", result)
			}
		})
	}
}

func TestUserSharesPluginToolsWithFutureBots(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	// Given a new package installed from global Tools.
	files := pluginSourceFixture(notesToolsManifest, notesToolsScript)
	body := api.PluginPackageInput{Entry: new("index.js"), Files: &files, ToolScope: &api.PluginToolScope{Shared: true}}
	d.must(t, http.MethodPost, pluginSettings, body, nil)
	// When a Bot joins after installation.
	var second apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Other bot", "provider": "faux", "modelId": "tool"}, &second, http.StatusCreated)
	// Then both Bots inherit access until the Owner restricts it.
	check := func(id string, read, list bool) {
		t.Helper()
		var got api.BotPluginToolList
		d.must(t, http.MethodGet, "/api/bots/"+id+"/integrations/plugin-tools", nil, &got)
		if len(got.Tools) != 2 || got.Tools[0].Selected != read || got.Tools[1].Selected != list {
			t.Fatalf("Bot %s expected read=%v list=%v, got %+v", id, read, list, got)
		}
	}
	check("default", true, true)
	waitToolReload(t, d)
	session := d.mainSession(t)
	if got := taskTool(t, d, session, "notes_list", map[string]any{}); got != "tool: notes list" {
		t.Fatal(got)
	}
	check(second.ID, true, true)
	selectPluginTools(t, d, []api.BotPluginToolRef{{Plugin: "notes", Tool: "read"}})
	d.stop()
	d = startDex(t, dir, "")
	check("default", true, false)
	check(second.ID, true, true)
	d.must(t, http.MethodPut, pluginSettings+"/notes/tools/scope", api.PluginToolScopeUpdate{ExpectedTools: []string{"read", "list"}, BotId: &second.ID}, nil)
	d.must(t, http.MethodPost, pluginSettings, body, nil)
	check("default", false, false)
	check(second.ID, true, true)

	waitToolReload(t, d)
	if got := taskTool(t, d, session, "notes_read", map[string]string{"id": "42"}); !strings.HasPrefix(got, "tool error:") {
		t.Fatal(got)
	}
	d.must(t, http.MethodDelete, pluginSettings+"/notes", nil, nil, http.StatusNoContent)
	body.ToolScope = &api.PluginToolScope{Shared: true, BotId: &second.ID}
	d.must(t, http.MethodPost, pluginSettings, body, nil, http.StatusBadRequest)
	body.ToolScope = &api.PluginToolScope{BotId: &second.ID}
	d.must(t, http.MethodPost, pluginSettings, body, nil)
	check("default", false, false)
	check(second.ID, true, true)
	d.must(t, http.MethodPut, pluginSettings+"/notes/tools/scope", api.PluginToolScopeUpdate{ExpectedTools: []string{"read", "list"}, Shared: true}, nil)
	check("default", true, true)
}

func TestUserCannotRestoreRevokedToolsFromStaleForms(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	// Given a Bot form that still shows a grant revoked in another window.
	installToolOnlyPlugin(t, d)
	read := api.BotPluginToolRef{Plugin: "notes", Tool: "read"}
	list := api.BotPluginToolRef{Plugin: "notes", Tool: "list"}
	selectPluginTools(t, d, []api.BotPluginToolRef{read})
	selectPluginTools(t, d, []api.BotPluginToolRef{})
	// When a stale form adds another tool, it cannot restore read.
	status, _ := d.call(t, http.MethodPut, pluginToolsPath, map[string]any{"expected": []api.BotPluginToolRef{read}, "tools": []api.BotPluginToolRef{read, list}})
	if status != http.StatusConflict {
		t.Errorf("stale Bot selection returned %d", status)
	}
	// Then a scope form that predates list cannot grant it either.
	status, _ = d.call(t, http.MethodPut, pluginSettings+"/notes/tools/scope", map[string]any{"shared": true, "expectedTools": []string{"read"}})
	if status != http.StatusConflict {
		t.Errorf("stale scope returned %d", status)
	}
	var got api.BotPluginToolList
	d.must(t, http.MethodGet, pluginToolsPath, nil, &got)
	for _, item := range got.Tools {
		if item.Selected {
			t.Errorf("stale form granted %s", item.Tool)
		}
	}
}

func TestUserInstallsFxEmbedWithReadAccess(t *testing.T) {
	t.Parallel()
	// Given a fresh workspace, FxEmbed is available without an upload.
	d := startDex(t, t.TempDir(), "")
	var list api.PluginList
	d.must(t, http.MethodGet, pluginSettings, nil, &list)
	if !slices.ContainsFunc(list.Builtins, func(p api.PluginPackageView) bool { return p.Manifest.Name == "fxembed" }) {
		t.Fatal("missing built-in fxembed")
	}

	// When the Owner installs FxEmbed and shares its tools with all Bots.
	d.must(t, http.MethodPost, pluginSettings, api.PluginPackageInput{Builtin: new("fxembed"), ToolScope: &api.PluginToolScope{Shared: true}}, nil)
	d.must(t, http.MethodPut, pluginSettings+"/fxembed/enabled", api.PluginEnableInput{Enabled: true}, nil)

	// Then the Bot can use all four tools until the Owner revokes access.
	var grants api.BotPluginToolList
	d.must(t, http.MethodGet, pluginToolsPath, nil, &grants)
	if len(grants.Tools) != 4 {
		t.Fatalf("tools: %+v", grants.Tools)
	}
	for _, g := range grants.Tools {
		if !g.Selected {
			t.Fatalf("unexpected grant: %+v", g)
		}
	}
	waitToolReload(t, d)
	sid := d.mainSession(t)
	invalidPost := map[string]string{"post": "https://example.org/42"}
	if got := taskTool(t, d, sid, "fxembed_status", invalidPost); !strings.Contains(got, "INVALID_INPUT") {
		t.Fatal(got)
	}
	selectPluginTools(t, d, []api.BotPluginToolRef{})
	waitToolReload(t, d)
	if got := taskTool(t, d, sid, "fxembed_status", invalidPost); !strings.Contains(got, "not available") {
		t.Fatal(got)
	}
}

func TestCoordinatorGrantRejectionPreservesOtherBots(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, nil, 201)
	installToolOnlyPlugin(t, d)
	selectPluginTools(t, d, []api.BotPluginToolRef{{Plugin: "notes", Tool: "read"}})
	requireCoordinatorReadOnly(t, d, "PUT", pluginSettings+"/notes/tools/scope", api.PluginToolScopeUpdate{ExpectedTools: []string{"read", "list"}, BotId: new("coordinator")})
	var grants api.BotPluginToolList
	d.must(t, "GET", pluginToolsPath, nil, &grants)
	if len(grants.Tools) != 2 || !grants.Tools[0].Selected || grants.Tools[1].Selected {
		t.Fatal(grants)
	}
}
