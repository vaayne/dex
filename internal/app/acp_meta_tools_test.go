package app_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/recally-io/dex/internal/acpproc"
	"github.com/recally-io/dex/internal/mcptest"
)

func TestUserCallsCustomAcpToolsFromStdioHTTPAndOAuth(t *testing.T) {
	t.Parallel()
	// Given a Bot with stdio and OAuth servers and a shared HTTP server.
	const vaultValue = `vault-"quoted"\value`
	const oauthToken = `oauth-"quoted"\token`
	const privateName = "private_identifier"
	const vaultToolName = "mcp__shared__" + privateName
	data, stdio, shared := t.TempDir(), t.TempDir(), t.TempDir()
	wrap := func(value string) string {
		return "Error: " + value + "\n```json\n" + value + "\n```"
	}
	writeFile(t, filepath.Join(stdio, "notes.txt"), wrap(taskJSON(t, map[string]string{"value": vaultValue})))
	maskedNote := wrap(`{"value":"[vault:ACP_META]"}`)
	writeFile(t, filepath.Join(shared, "notes.txt"), taskJSON(t, map[string]string{"value": vaultValue}))
	remote := httptest.NewServer(&mcptest.Server{Dir: shared, MetaSecret: vaultValue, ExtraName: privateName})
	t.Cleanup(remote.Close)
	oauth := &mcptest.Server{Dir: t.TempDir(), StructuredRead: true, MetaSecret: oauthToken,
		MetaSchemaValue: jsontext.Value(mcpFixtureRefreshToken)}
	writeFile(t, filepath.Join(oauth.Dir, "notes.txt"), taskJSON(t, map[string]string{"value": oauthToken}))
	fixture := startMcpOAuthFixtureWithToken(t, oauthToken, oauth)
	seedMCP(t, data, "", map[string]any{"shared": map[string]any{"type": "http", "url": remote.URL + "/mcp"}})
	seedMCP(t, data, "default", map[string]any{
		"local": stdioServer(t, stdio),
		"oauth": map[string]any{"type": "http", "url": fixture.origin + "/mcp", "oauth": map[string]string{"clientId": "notes-client", "clientSecret": "vault:NOTES_OAUTH"}},
	})
	d := startDex(t, data, "")
	for name, value := range map[string]string{"NOTES_OAUTH": "private-client-secret", "ACP_META": vaultValue,
		"PRIVATE_NAME": privateName, "PRIVATE_IMAGE": "c2VjcmV0LWltYWdl", "PRIVATE_MIME": "image/private-type"} {
		d.must(t, http.MethodPut, "/api/bots/default/vault", map[string]string{"scope": "agent", "name": name, "value": value}, nil)
	}
	authorizeAcpMcpFixture(t, d, fixture)
	if status, body := d.reload(t); status != http.StatusOK {
		t.Fatalf("reload: %d %s", status, body)
	}
	registerAcpProvider(t, d)
	project := t.TempDir()
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)
	turn := d.send(t, id, "Read the notes")
	client := connectAcpMCP(t, awaitAcpMCP(t, project, "resume"))

	// When the CLI searches, it receives masked metadata and the exact JS call hint.
	search := func(name string) string {
		t.Helper()
		result := callAcpMeta(t, client, "tool_search", map[string]any{"query": name})
		for _, block := range result.Content {
			if text, ok := block.(*mcp.TextContent); !result.IsError && ok && (strings.HasPrefix(text.Text, name+"\n") || strings.HasPrefix(text.Text, name+" [read-only]\n")) {
				return text.Text
			}
		}
		t.Errorf("tool_search did not find %s", name)
		return ""
	}
	for _, name := range []string{"mcp__local__read", "mcp__oauth__read", "bot_get"} {
		if !strings.Contains(search(name), "Promise<") {
			t.Errorf("tool_search did not return a signature for %s", name)
		}
	}
	if text := search("mcp__shared__foo-bar"); !strings.Contains(text, `tools["mcp__shared__foo-bar"]`) ||
		!strings.Contains(text, `Hyphen alias example: {"value":"[vault:ACP_META]"}`) || strings.Count(text, "[vault:ACP_META]") != 3 {
		t.Error("search did not mask the description, enum, and const or show the exact name")
	}
	if text := search("mcp__oauth__foo-bar"); !strings.Contains(text, `Hyphen alias example: {"value":"[hidden]"}`) || strings.Count(text, "[hidden]") != 3 {
		t.Error("tool_search did not mask the OAuth description and both numeric schema values")
	}
	filtered := callAcpMeta(t, client, "tool_search", map[string]any{"query": vaultToolName})
	for _, block := range filtered.Content {
		if text, ok := block.(*mcp.TextContent); ok && strings.Contains(text.Text, vaultToolName) {
			t.Error("tool_search exposed a tool name containing a Vault value")
		}
	}
	if called := callAcpTool(t, client, vaultToolName, nil); !called.IsError || !strings.Contains(acpMCPText(t, called), "unknown tool") {
		t.Error("call_tool reached a tool whose name contains a Vault value")
	}
	setup := waitTaskFile(t, filepath.Join(project, "acp-mcp-resume"))
	_, index, found := strings.Cut(setup, "Connected user MCP servers: ")
	if names, _, _ := strings.Cut(index, "."); !found || !strings.Contains(names, "local (4 tools)") || !strings.Contains(names, "oauth (8 tools)") || !strings.Contains(names, "shared (9 tools)") {
		t.Fatalf("unexpected user MCP index: %q", names)
	}

	byServer := callAcpMeta(t, client, "tool_search", map[string]any{"query": "local", "limit": 25})
	foundLocal := slices.ContainsFunc(byServer.Content, func(block mcp.Content) bool {
		text, ok := block.(*mcp.TextContent)
		return ok && strings.HasPrefix(text.Text, "mcp__local__read")
	})
	if byServer.IsError || !foundLocal || strings.Contains(setup, "mcp__local__read") {
		t.Fatal("expected tool discovery by server name without an inline tool index")
	}

	// Then single calls return text, structured results, and images via the bridge.
	if got := requireAcpToolText(t, client, "mcp__local__read", nil); got != maskedNote {
		t.Error("call_tool did not mask secrets in prefixed and fenced JSON")
	}
	for name, want := range map[string]string{"mcp__shared__read": "[vault:ACP_META]", "mcp__oauth__read": "[hidden]"} {
		var got map[string]string
		result := requireAcpToolText(t, client, name, nil)
		if json.Unmarshal([]byte(result), &got) != nil || got["value"] != want {
			t.Fatalf("%s returned an unexpected value", name)
		}
	}
	result := callAcpTool(t, client, "mcp__shared__image", nil)
	if result.IsError || len(result.Content) != 1 {
		t.Fatal("image call failed")
	}
	if image, ok := result.Content[0].(*mcp.ImageContent); !ok || string(image.Data) != "image" || image.MIMEType != "image/png" {
		t.Fatal("call_tool did not return the original image")
	}

	if result := callAcpTool(t, client, "mcp__shared__private_images", nil); result.IsError || len(result.Content) != 0 {
		t.Error("call_tool did not drop images with Vault values in their data or MIME type")
	}

	// The script checks the values inside the VM. Its output cannot hide a leak behind a second mask.
	code := `const [bot, local, shared, oauth, hyphen, exact, image] = await Promise.all([
  tools.bot_get({bot: "default"}), tools.mcp__local__read(), tools.mcp__shared__read(),
  tools.mcp__oauth__read(), tools["mcp__shared__foo-bar"](), tools["mcp__shared__foo_bar"](),
  tools.mcp__shared__image()
]);
let rejected = false;
try { await tools.mcp__shared__fail(); } catch (err) { rejected = String(err).includes("failed on purpose: [vault:ACP_META]"); }
const describe = name => ALL_TOOLS.find(t => t.name === name).description;
const privateName = ` + taskJSON(t, vaultToolName) + `;
let missing = false;
try { await tools[privateName](); } catch (err) { missing = String(err).includes("does not exist"); }
return bot && local === ` + taskJSON(t, maskedNote) + ` && shared.value === "[vault:ACP_META]" && oauth.value === "[hidden]" &&
  hyphen === "foo-bar" && exact === "foo_bar" && rejected &&
  describe("mcp__shared__foo_bar") === 'foo_bar example: {"value":"[vault:ACP_META]"}' &&
  describe("mcp__oauth__foo_bar") === 'foo_bar example: {"value":"[hidden]"}' &&
  image === "[image omitted in codemode; use call_tool for images]" &&
  missing && ALL_TOOLS.every(t => t.name !== privateName);`
	result = callAcpMeta(t, client, "codemode", map[string]any{"code": code})
	if text := acpMCPText(t, result); result.IsError || text != "true" {
		t.Fatalf("codemode did not use masked results and exact names: %s", text)
	}
	finishAcpMCP(t, release, d, turn)
}

func TestUserGetsSeparateAcpMcpAndAPIBodyLimits(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	project := t.TempDir()
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)
	turn := d.send(t, id, "Hold the ACP grant")
	grant := awaitAcpMCP(t, project, "resume")

	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"codemode","arguments":{"code":"` +
		strings.Repeat(" ", acpproc.AcpMCPMessageLimit) + `"}}}`
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, grant.URL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+grant.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := d.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("ACP MCP: status %d for %d bytes, want 413", resp.StatusCode, len(body))
	}
	d.must(t, http.MethodPut, "/api/bots/default/vault", map[string]string{
		"scope": "agent", "name": "TEST_VALUE", "value": strings.Repeat("a", 300<<10),
	}, nil, http.StatusRequestEntityTooLarge)
	finishAcpMCP(t, release, d, turn)
}

func authorizeAcpMcpFixture(t *testing.T, d *dex, fixture *mcpOAuthFixture) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(client.CloseIdleConnections)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, d.srv.URL+"/api/bots/default/integrations/mcp/oauth/oauth", strings.NewReader(`{"scope":"agent"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", d.srv.URL)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var start struct {
		AuthorizationURL string `json:"authorizationUrl"`
	}
	if resp.StatusCode != http.StatusOK || json.UnmarshalRead(resp.Body, &start) != nil {
		t.Fatalf("OAuth start: status %d", resp.StatusCode)
	}
	auth, err := url.Parse(start.AuthorizationURL)
	if err != nil {
		t.Fatal(err)
	}
	q := auth.Query()
	fixture.challenge.Store(q.Get("code_challenge"))
	callback := q.Get("redirect_uri") + "?" + url.Values{"state": {q.Get("state")}, "code": {"good"}, "iss": {fixture.origin + "/tenant"}}.Encode()
	req, err = http.NewRequestWithContext(t.Context(), http.MethodGet, callback, nil)
	if err != nil {
		t.Fatal(err)
	}
	completed, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer completed.Body.Close()
	if completed.StatusCode != http.StatusSeeOther || completed.Header.Get("Location") != "/b/default/integrations" {
		t.Fatalf("OAuth callback: status %d, location %q", completed.StatusCode, completed.Header.Get("Location"))
	}
}

func TestUserApprovesAcpToolCallsOutsideCodemode(t *testing.T) {
	t.Parallel()
	// Given a policy for code scripts and a user MCP tool that writes a note.
	data, notes := t.TempDir(), t.TempDir()
	seedMCP(t, data, "default", map[string]any{"notes": stdioServer(t, notes)})
	d := startDex(t, data, "")
	manifest := strings.Replace(guardManifest, `["notes_file","bash"]`, `["codemode","tool_search","mcp__notes__append"]`, 1)
	installAcpPolicy(t, d, manifest, `globalThis.dexPlugin = {
 webhook() { return { response: { status: 204 }, events: [] }; },
 hooks: { toolBefore(r) {
  if (r.tool === "tool_search") return {decision: "deny", reason: "Search denied."};
  if (r.tool === "codemode") {
    if (r.caller !== "model" || r.arguments.code.includes("denyOuter")) return {decision: "deny", reason: "Script denied."};
    return {decision: r.arguments.code.includes("askOuter") ? "ask" : "allow"};
  }
  return {decision: "ask", reason: "Check the note."};
} } };`)
	registerAcpProvider(t, d)
	project := t.TempDir()
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)
	first := d.send(t, id, "Write a note")
	client := connectAcpMCP(t, awaitAcpMCP(t, project, "resume"))
	requireError := func(result *mcp.CallToolResult, want string) {
		t.Helper()
		if text := acpMCPText(t, result); !result.IsError || !strings.Contains(text, want) {
			t.Fatalf("want error containing %q, got %q", want, text)
		}
	}

	// The outer gate blocks the script. The nested gate blocks the write without a Question.
	requireError(callAcpMeta(t, client, "tool_search", map[string]any{"query": "notes"}), "Search denied.")
	requireError(callAcpMeta(t, client, "codemode", map[string]any{"code": `return "denyOuter";`}), "Script denied.")
	requireError(callAcpMeta(t, client, "codemode", map[string]any{"code": `return await tools.mcp__notes__append({text: "note"});`}), "Use call_tool for mcp__notes__append")
	if q := d.question(t, id); q != nil {
		t.Fatalf("a nested call created a Question: %+v", q)
	}
	args := map[string]any{"text": "note"}
	requireError(callAcpTool(t, client, "mcp__notes__append", args), "asked the Owner")
	if got := readNotes(t, notes); got != "" {
		t.Fatalf("a blocked tool wrote notes: %q", got)
	}
	finishAcpMCP(t, release, d, first)

	// The Owner approves the exact direct call. An outer Ask also stops the VM and asks the Owner.
	q := d.awaitQuestion(t, id, "open")
	if err := os.Remove(filepath.Join(project, "acp-mcp-resume")); err != nil {
		t.Fatal(err)
	}
	second := d.answer(t, id, q.ID, "Allow mcp__notes__append once", http.StatusAccepted)
	client = connectAcpMCP(t, awaitAcpMCP(t, project, "resume"))
	if text := requireAcpToolText(t, client, "mcp__notes__append", args); text != "appended 1" {
		t.Fatalf("approved note write: %q", text)
	}
	requireError(callAcpMeta(t, client, "codemode", map[string]any{"code": `return "askOuter";`}), "asked the Owner")
	finishAcpMCP(t, release, d, second)
	if q := d.awaitQuestion(t, id, "open"); !strings.Contains(q.Text, "codemode") {
		t.Fatalf("outer Ask did not ask for codemode: %+v", q)
	}
}
