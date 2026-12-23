package app_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vaayne/dex/internal/api"
)

const managedPluginFixture = `export default definePlugin({
  apiVersion: 2, name: "fixture", version: "1.0.0",
  tools: {config: {schema: {type: "object"}, secrets: []}, definitions: [
    {name: "hello", description: "Say hello", parameters: {type: "object"}}
  ]},
  handlers: {tools: {async hello() {
    await dex.log.info("hello fixture");
    return {content: "hello"};
  }}}
})`

func TestUserManagesPluginFromNativeAndCodeMode(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	session := d.newSession(t).ID
	call := func(tool string, args any, want ...string) {
		t.Helper()
		got := taskTool(t, d, session, tool, args)
		for _, part := range want {
			if !strings.Contains(got, part) {
				t.Fatalf("%s = %s, want %q", tool, got, part)
			}
		}
	}

	// Given an ordinary Session, the list tool includes installed and built-in plugins.
	call("plugin_list", map[string]any{}, "tool: ", `"builtins"`, `"installed"`)
	// When the user saves a valid Plugin, the source becomes active with its Tools disabled.
	path := "fixture.ts"
	var first api.PluginReloadStatus
	taskToolJSON(t, d, session, "plugin_write", map[string]any{"path": path, "content": managedPluginFixture}, &first)
	if first.Status != "active" || first.Candidate == nil || first.ActiveDigest == nil {
		t.Fatalf("new Plugin state = %s", taskJSON(t, first))
	}
	call("plugin_list", map[string]any{"logsFor": "fixture"}, `"name":"fixture"`, `"enabled":false`, `"logs":[]`)
	call("fixture_hello", map[string]any{}, "tool error:")
	d.must(t, http.MethodPut, pluginSettings+"/fixture/modules/tools/enabled", api.PluginModuleEnableInput{
		Enabled: true, Digest: first.Candidate.Digest,
	}, nil, http.StatusOK)
	selectPluginTools(t, d, []api.BotPluginToolRef{{Plugin: "fixture", Tool: "hello"}})
	waitToolReload(t, d)
	call("plugin_read", map[string]any{"path": path}, `"readOnly":false`, "definePlugin")
	// Then a declaration that requests more permissions and a broken draft both keep the active digest.
	call("plugin_edit", map[string]any{"path": path, "oldText": `config: {schema: {type: "object"}, secrets: []}`,
		"newText": `config: {schema: {type: "object"}, secrets: ["TOKEN"]}`},
		`"status":"pending"`, `"activeDigest":"`+first.Candidate.Digest+`"`)
	call("plugin_edit", map[string]any{"path": path, "oldText": "definePlugin({", "newText": "definePlugin(;"},
		`"status":"error"`, `"activeDigest":"`+first.Candidate.Digest+`"`, "fixture.ts")
	call("fixture_hello", map[string]any{}, "tool: hello")
	call("plugin_list", map[string]any{"logsFor": "fixture"}, "hello fixture")
	call("plugin_read", map[string]any{"path": "builtin/github/index.ts"}, `"readOnly":true`, "definePlugin")
	call("plugin_read", map[string]any{"path": "builtin/sdk/index.d.ts"}, `"readOnly":true`, "definePlugin")
	call("plugin_write", map[string]any{"path": "github.ts", "content": managedPluginFixture}, "tool error:", "read-only")
	call("plugin_delete", map[string]any{"path": "github.ts"}, "tool error:", "read-only")
	call("plugin_delete", map[string]any{"path": "github"}, "tool error:", "read-only")
	// Code mode can repair the draft and read it back within one turn.
	code := fmt.Sprintf(`const reload = JSON.parse(await tools.plugin_write({path:%q,content:%s}));
const source = JSON.parse(await tools.plugin_read({path:%q}));
await tools.plugin_data_write({plugin:"fixture",kind:"kv",key:"seen",value:true});
const seen = JSON.parse(await tools.plugin_data_read({plugin:"fixture",kind:"kv",key:"seen"}));
return {status:reload.status, repaired:source.content.includes("definePlugin({"), seen};`, path, taskJSON(t, managedPluginFixture), path)
	call("codemode", map[string]any{"code": code}, `"status":"active"`, `"repaired":true`, `"seen":true`)

	call("plugin_delete", map[string]any{"path": path}, `"status":"missing"`, `"activeDigest":"`+first.Candidate.Digest+`"`)
	call("plugin_write", map[string]any{"path": path, "content": managedPluginFixture}, `"status":"active"`)
	call("plugin_delete", map[string]any{"path": "fixture"}, `"status":"deleted"`)
	call("plugin_read", map[string]any{"path": path}, "tool error:")
	waitToolReload(t, d)
	call("fixture_hello", map[string]any{}, "tool error:")
	var list api.PluginList
	taskToolJSON(t, d, session, "plugin_list", map[string]any{}, &list)
	if slices.ContainsFunc(list.Installed, func(p api.InstalledPlugin) bool { return p.Manifest.Name == "fixture" }) ||
		slices.ContainsFunc(list.Drafts, func(p api.PluginReloadStatus) bool { return p.Name == "fixture" }) {
		t.Fatalf("whole Plugin delete left an installed package or draft: %s", taskJSON(t, list))
	}
}

func TestUserManagesPluginDataFromConnectedCLI(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerCLIProvider(t, d)
	project := t.TempDir()
	release := holdCLIMCP(t, project)
	finish := cliToolListTurn(t, d, "Web")(cliProviderID, "default", project)
	client := connectCLIMCP(t, awaitCLIMCP(t, project))

	// Given an installed Plugin that has no Tool grant.
	call := func(name string, args map[string]any, want ...string) {
		t.Helper()
		got := requireCLIToolText(t, client, name, args)
		for _, part := range want {
			if !strings.Contains(got, part) {
				t.Fatalf("%s = %s, want %q", name, got, part)
			}
		}
	}
	call("plugin_list", nil, `"available":true`)
	written := requireCLIToolText(t, client, "plugin_write", map[string]any{"path": "fixture.ts", "content": managedPluginFixture})
	var first api.PluginReloadStatus
	if err := json.Unmarshal([]byte(written), &first); err != nil || first.Status != "active" || first.Candidate == nil || first.ActiveDigest == nil {
		t.Fatalf("new Plugin state = %s, %v", written, err)
	}

	// When data tools save files and KV values, the CLI can list, read and delete both kinds.
	call("plugin_data_write", map[string]any{"plugin": "fixture", "kind": "fs", "path": "feed.txt", "content": "hello"})
	call("plugin_data_list", map[string]any{"plugin": "fixture", "kind": "fs"}, "feed.txt")
	call("plugin_data_read", map[string]any{"plugin": "fixture", "kind": "fs", "path": "feed.txt", "offset": 1, "limit": 2}, "ZWw=", `"nextOffset":3`)
	requireCLIToolError(t, client, "plugin_data_read", map[string]any{"plugin": "fixture", "kind": "fs", "path": "../feed.txt"}, "path")
	call("plugin_data_delete", map[string]any{"plugin": "fixture", "kind": "fs", "path": "feed.txt"})
	call("plugin_data_write", map[string]any{"plugin": "fixture", "kind": "kv", "key": "index", "value": nil, "ttlSeconds": 60})
	call("plugin_data_list", map[string]any{"plugin": "fixture", "kind": "kv"}, "index", "expiresAt")
	call("plugin_data_read", map[string]any{"plugin": "fixture", "kind": "kv", "key": "index"}, "null")
	call("plugin_data_delete", map[string]any{"plugin": "fixture", "kind": "kv", "key": "index"})
	// Then the deleted key is absent.
	requireCLIToolError(t, client, "plugin_data_read", map[string]any{"plugin": "fixture", "kind": "kv", "key": "index"}, "")
	if _, err := release.WriteString("release\n"); err != nil {
		t.Fatal(err)
	}
	finish()
}

func TestUserAutomationCannotDiscoverOrCallPluginManagement(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerCLIProvider(t, d)
	project := t.TempDir()
	release := holdCLIMCP(t, project)
	start := cliToolListTurn(t, d, "Automation")

	// Given an Automation run with no Owner input, neither runtime offers plugin management.
	native := start("faux", "all-tools", project)()
	if strings.Contains(native, "plugin_list") || strings.Contains(native, "plugin_data_write") {
		t.Fatalf("Automation sees plugin management tools: %s", native)
	}
	finish := start(cliProviderID, "default", project)
	client := connectCLIMCP(t, awaitCLIMCP(t, project))
	search := callCLIMeta(t, client, "tool_search", map[string]any{"query": "plugin_data_write"})
	for _, entry := range search.Content {
		if result, ok := entry.(*mcp.TextContent); ok && strings.HasPrefix(result.Text, "plugin_data_write\n") {
			t.Fatalf("Automation discovers plugin data writes: %s", result.Text)
		}
	}
	requireCLIToolError(t, client, "plugin_list", nil, "unknown tool")
	if _, err := release.WriteString("release\n"); err != nil {
		t.Fatal(err)
	}
	finish()
}
