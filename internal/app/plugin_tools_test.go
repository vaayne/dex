package app_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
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
    if ("sourceId" in r || "links" in r || "secrets" in r) throw Error("unexpected request fields");
    return {content: "note " + r.args.id + " " + r.config.label};
  },
  list() { return {content: "notes list"}; }
} };`

func installToolOnlyPlugin(t *testing.T, d *dex) {
	t.Helper()
	installPluginFixture(t, d, notesToolsManifest, notesToolsScript)
	d.must(t, http.MethodPut, pluginSettings+"/notes/tools/config", api.PluginConfig{"label": "shared"}, nil, http.StatusOK)
}

func installPluginFixture(t *testing.T, d *dex, manifest, script string) api.PluginPackageView {
	t.Helper()
	files := pluginSourceFixture(manifest, script)
	entry := "index.js"
	var preview api.PluginPackageView
	d.must(t, http.MethodPost, pluginSettings+"/inspect", api.PluginPackageInput{Entry: &entry, Files: &files}, &preview)
	d.must(t, http.MethodPost, pluginSettings, api.InstallPluginJSONBody{
		Entry: &entry, Files: &files, Digest: preview.Digest, Permissions: preview.Permissions,
	}, nil, http.StatusOK)
	d.must(t, http.MethodPut, pluginSettings+"/"+preview.Manifest.Name+"/modules/tools/enabled", api.PluginModuleEnableInput{
		Enabled: true, Digest: preview.Digest,
	}, nil, http.StatusOK)
	return preview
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
	// Given an installed Tools module with no Sources and two tools.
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
	if got := count(t, sessionDB(t, d), "SELECT count(*) FROM operations WHERE action = 'notes_read'"); got != 2 {
		t.Fatalf("expected two saved native results, got %d", got)
	}
}

func TestUserEditsOtherGrantsWhileOneToolsModuleIsOff(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	notes := installPluginFixture(t, d, notesToolsManifest, notesToolsScript)
	installPluginFixture(t, d, strings.Replace(notesToolsManifest, "notes", "books", 1), notesToolsScript)

	// Given two grants, one of which is temporarily unavailable.
	read := api.BotPluginToolRef{Plugin: "notes", Tool: "read"}
	selectPluginTools(t, d, []api.BotPluginToolRef{read, {Plugin: "books", Tool: "read"}})
	d.must(t, http.MethodPut, pluginSettings+"/notes/modules/tools/enabled", api.PluginModuleEnableInput{
		Enabled: false, Digest: notes.Digest,
	}, nil, http.StatusOK)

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

	// Once removed, the grant cannot be restored while the module is off.
	selectPluginTools(t, d, []api.BotPluginToolRef{})
	d.must(t, http.MethodPut, pluginToolsPath, api.BotPluginToolSelection{
		Tools: []api.BotPluginToolRef{read},
	}, nil, http.StatusBadRequest)
}

func TestUserKeepsGrantedToolsWhenTogglingSources(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	id := d.mainSession(t)
	manifest := strings.Replace(notesToolsManifest, `"tools":{`, `"sources":{
		"config":{"schema":{"type":"object"},"secrets":[]},"webhook":{"maxBody":1024}
	},"tools":{`, 1)
	script := strings.Replace(notesToolsScript, `{ tools:`, `{
		webhook() { return {response:{status:204}, events:[]}; },
		tools:`, 1)

	// Given a dual-module package with an active Source and a granted tool.
	pkg := installPluginFixture(t, d, manifest, script)
	setSources := func(enabled bool) {
		t.Helper()
		d.must(t, http.MethodPut, pluginSettings+"/notes/modules/sources/enabled", api.PluginModuleEnableInput{
			Enabled: enabled, Digest: pkg.Digest,
		}, nil, http.StatusOK)
	}
	setSources(true)
	var source api.Source
	d.must(t, http.MethodPost, "/api/settings/sources", api.CreateSourceInput{
		Name: "Notes", Plugin: "notes", BotId: "default", Config: api.PluginConfig{}, Enabled: true,
	}, &source, http.StatusCreated)
	if source.HookPath == nil {
		t.Fatal("missing webhook path")
	}
	selectPluginTools(t, d, []api.BotPluginToolRef{{Plugin: "notes", Tool: "list"}})
	waitToolReload(t, d)
	if got := taskTurn(t, d, id, `notes_list {}`); got != "tool: notes list" {
		t.Fatalf("tool before toggling Sources: %q", got)
	}
	pluginRequest(t, d, http.MethodPost, *source.HookPath, "", nil, nil, http.StatusNoContent)

	// When the Owner disables and enables Sources, the delivery route follows that setting.
	// Then the same Bot can still call the tool after each reload with its existing grant.
	for _, enabled := range []bool{false, true} {
		setSources(enabled)
		want := http.StatusNotFound
		if enabled {
			want = http.StatusNoContent
		}
		pluginRequest(t, d, http.MethodPost, *source.HookPath, "", nil, nil, want)
		waitToolReload(t, d)
		if got := taskTurn(t, d, id, `notes_list {}`); got != "tool: notes list" {
			t.Fatalf("tool with Sources enabled=%t: %q", enabled, got)
		}
	}
}

func TestUserToolSharesItsOwnCredentialAndCannotUseADeclaredWriteMethod(t *testing.T) {
	t.Parallel()
	const toolSecret = "synthetic-tools-credential"
	const sourceSecret = "synthetic-sources-credential"
	const manifest = `{
	  "apiVersion":2,"name":"fixture","version":"1",
	  "sources":{"config":{"schema":{},"secrets":["token"]},"webhook":{"maxBody":1024}},
	  "tools":{
	    "config":{"schema":{},"secrets":["token"]},
	    "fetch":{"origins":[{"origin":"https://api.github.com","methods":["GET","POST"]}]},
	    "definitions":[{"name":"fetch","description":"Read from the fixture.",
	      "parameters":{"type":"object","properties":{"method":{"enum":["GET","POST"]}},"required":["method"],"additionalProperties":false}}]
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
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+toolSecret {
			t.Error("unexpected upstream method or credential")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(toolSecret))
	}))
	t.Cleanup(upstream.Close)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), PluginHTTPClient: githubAPIClient(t, upstream)})

	// Given one package with independent Tools and Sources credentials of the same name.
	pkg := installPluginFixture(t, d, manifest, script)
	d.must(t, http.MethodPut, pluginSettings+"/fixture/modules/sources/enabled", api.PluginModuleEnableInput{
		Enabled: true, Digest: pkg.Digest,
	}, nil, http.StatusOK)
	var source api.Source
	d.must(t, http.MethodPost, "/api/settings/sources", api.CreateSourceInput{
		Name: "Fixture", Plugin: "fixture", BotId: "default", Config: api.PluginConfig{}, Enabled: true,
	}, &source, http.StatusCreated)
	d.must(t, http.MethodPut, "/api/settings/sources/"+source.Id+"/secrets/token", map[string]string{"value": sourceSecret}, nil, http.StatusNoContent)
	d.must(t, http.MethodPut, pluginSettings+"/fixture/tools/secrets/token", map[string]string{"value": toolSecret}, nil, http.StatusNoContent)
	selectPluginTools(t, d, []api.BotPluginToolRef{{Plugin: "fixture", Tool: "fetch"}})
	waitToolReload(t, d)

	// When the Bot calls the granted tool, the host injects the Tools credential and filters its reflection.
	id := d.mainSession(t)
	if got := taskTool(t, d, id, "fixture_fetch", map[string]string{"method": "GET"}); got != "tool: reflected=[secret]" {
		t.Fatalf("unexpected read result: %q", got)
	}
	// The same grant does not authorize an external write, even if the package declares POST.
	if got := taskTool(t, d, id, "fixture_fetch", map[string]string{"method": "POST"}); !strings.HasPrefix(got, "tool error:") {
		t.Fatalf("unexpected write result: %q", got)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("expected one upstream read, got %d requests", got)
	}
}

func TestUserStopsAnActivePluginCallAndGetsAnUncertainReceipt(t *testing.T) {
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

	// Then Dex records the uncertain outcome of the same call.
	conn := sessionDB(t, d)
	eventually(t, "the uncertain plugin receipt", func() (bool, any) {
		var result string
		err := conn.QueryRowContext(t.Context(), "SELECT result FROM operations WHERE source_request_id = ? AND action = 'fixture_fetch'", request).Scan(&result)
		return err == nil && strings.Contains(result, "The action may have run."), fmt.Sprintf("%v %s", err, result)
	})
}

func TestUserKeepsRunningToolResultAcrossReloadUnlessGrantIsRevoked(t *testing.T) {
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
			pkg := installPluginFixture(t, d, manifest, script)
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

			files := pluginSourceFixture(manifest, strings.Replace(script, "old code", "new code", 1))
			var candidate api.PluginPackageView
			d.must(t, http.MethodPost, pluginSettings+"/inspect",
				api.PluginPackageInput{Entry: new("index.js"), Files: &files}, &candidate)
			if candidate.Digest == pkg.Digest {
				t.Fatal("editing the handler kept its old digest")
			}
			d.must(t, http.MethodPost, pluginSettings, api.InstallPluginJSONBody{
				Entry: new("index.js"), Files: &files, Digest: candidate.Digest, Permissions: candidate.Permissions,
			}, nil, http.StatusOK)
			if revoke {
				selectPluginTools(t, d, []api.BotPluginToolRef{})
				selectPluginTools(t, d, ref)
			}
			// Let the existing VM finish after the new code and any grant change are committed.
			release <- struct{}{}
			var result string
			conn := sessionDB(t, d)
			eventually(t, "the running plugin tool receipt", func() (bool, any) {
				err := conn.QueryRowContext(t.Context(), "SELECT result FROM operations WHERE source_request_id = ? AND action = 'fixture_fetch'", request).Scan(&result)
				return err == nil, fmt.Sprintf("%v %s", err, result)
			})
			if revoke {
				if !strings.Contains(result, "changed during the call") || strings.Contains(result, "old code") {
					t.Fatalf("the restored grant validated a revoked call: %s", result)
				}
			} else if !strings.Contains(result, "old code") || strings.Contains(result, "isError") {
				t.Fatalf("same-permission reload discarded the running call: %s", result)
			}
		})
	}
}
