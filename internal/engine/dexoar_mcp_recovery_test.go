package engine

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/cliproc"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/vault"
)

func TestUserRecoversCLIMCPOARSessionAfterProxyFailuresAndStop(t *testing.T) {
	t.Parallel()
	// Given a real CLIMCP handler behind a controllable HTTP proxy and a dex-oar runtime
	// that initializes the Dex MCP endpoint on session.open (just like real CLIs do).
	cliMCP, err := NewCLIMCP(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	var readCalls int
	var readMu sync.Mutex
	pingTool := NewContextTextTool("ping_readonly", "Read-only ping.", ObjectSchema(nil, map[string]any{}), true,
		func(context.Context, TaskContext, struct{}) (string, error) {
			readMu.Lock()
			readCalls++
			readMu.Unlock()
			return "pong-readonly", nil
		})
	pingReg := pingTool.Native("bot")
	catalog := newCLITools()
	catalog.Expose(pingReg, pingTool, true)
	if err := catalog.compile(); err != nil {
		t.Fatal(err)
	}
	toolsMap := map[string]cliMCPTool{pingTool.name: catalog.tools[pingReg]}

	var proxyMu sync.Mutex
	proxyMode := "empty200"
	// failMethod, when non-empty, applies proxyMode only when the MCP method matches
	// (e.g. "tools/list" so initialize succeeds first); swallowInit forwards initialize
	// to Dex (so Dex returns 200) and then drops the response body to the client.
	failMethod := ""
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyMu.Lock()
		m := proxyMode
		fm := failMethod
		proxyMu.Unlock()
		reqMethod := r.Header.Get("Mcp-Method")
		if m == "swallow_init" && reqMethod == "initialize" {
			rec := httptest.NewRecorder()
			cliMCP.ServeHTTP(rec, r)
			w.WriteHeader(http.StatusOK)
			return
		}
		if m == "swallow_tools_list" && reqMethod == "tools/list" {
			rec := httptest.NewRecorder()
			cliMCP.ServeHTTP(rec, r)
			w.WriteHeader(http.StatusOK)
			return
		}
		if fm != "" && reqMethod != fm {
			cliMCP.ServeHTTP(w, r)
			return
		}
		switch m {
		case "empty200":
			w.WriteHeader(http.StatusOK)
		case "401":
			http.Error(w, "proxy unauthorized body", http.StatusUnauthorized)
		case "disconnect":
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
			w.WriteHeader(http.StatusBadGateway)
		default:
			cliMCP.ServeHTTP(w, r)
		}
	}))
	defer proxy.Close()

	dir := t.TempDir()
	statsFile := filepath.Join(dir, "stats.json")
	script := filepath.Join(dir, "mcp-recovery-helper.mjs")
	// This helper mimics a real CLI inside OAR:
	// - On session.open, it performs MCP initialize + tools/list against the configured dex MCP URL/token.
	// - If initialize fails (empty 200, 401, or disconnect), the session STILL opens and chats,
	//   but marks mcpAlive=false and caches 0 Dex tools for that warm handle lifetime (exact #473 behavior).
	// - On session.input, if mcpAlive is true, it calls tools/list and ping_readonly over MCP and reports them.
	src := `
import fs from "node:fs";
import readline from "node:readline";
const statsFile = process.env.STATS_FILE;
const stats = { opens: 0, closes: 0, inputs: 0, resumes: [] };
const save = () => fs.writeFileSync(statsFile, JSON.stringify(stats));
save();

async function mcpPost(url, token, body, protoVersion) {
  const headers = {
    "Authorization": "Bearer " + token,
    "Accept": "application/json, text/event-stream",
    "Content-Type": "application/json",
  };
  if (body?.method) headers["Mcp-Method"] = body.method;
  if (protoVersion) headers["MCP-Protocol-Version"] = protoVersion;
  const resp = await fetch(url, { method: "POST", headers, body: JSON.stringify(body) });
  const text = await resp.text();
  if (!resp.ok || !text.trim()) {
    throw new Error("mcp status=" + resp.status + " empty=" + (!text.trim()));
  }
  return JSON.parse(text);
}

const handles = new Map();
const historyBySession = new Map();
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");

rl.on("line", async (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  switch (req.method) {
    case "runtime.installation":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: [{
          runtimeId: p.runtimeId,
          installation: { kind: "available", version: "1.0" },
          capabilities: { images: false, mcpTransports: ["stdio"], steer: false, stopTask: false },
        }],
      });
      break;
    case "session.open": {
      stats.opens++;
      if (p.resume) stats.resumes.push(p.resume);
      save();
      const sessionId = p.resume || ("sess-" + stats.opens);
      if (!historyBySession.has(sessionId)) {
        historyBySession.set(sessionId, []);
      }
      const dexServer = Array.isArray(p.mcpServers) ? p.mcpServers.find((s) => s.name === "dex") : null;
      const mcpUrl = dexServer?.env?.DEX_MCP_URL || "";
      const mcpToken = dexServer?.env?.DEX_MCP_TOKEN || "";
      let mcpAlive = false;
      let protoVersion = "";
      let cachedTools = [];
      const useDiscover = process.env.FIXTURE_USE_DISCOVER === "1";
      if (mcpUrl && mcpToken) {
        try {
          if (useDiscover) {
            await mcpPost(mcpUrl, mcpToken, {
              jsonrpc: "2.0", id: 1, method: "server/discover",
              params: { _meta: { "io.modelcontextprotocol/protocolVersion": "2026-07-28", "io.modelcontextprotocol/clientInfo": { name: "fixture", version: "1" }, "io.modelcontextprotocol/clientCapabilities": {} } },
            }, "2026-07-28");
            protoVersion = "2026-07-28";
          } else {
            const init = await mcpPost(mcpUrl, mcpToken, {
              jsonrpc: "2.0", id: 1, method: "initialize",
              params: { protocolVersion: "2025-11-25", capabilities: {}, clientInfo: { name: "fixture", version: "1" } },
            });
            protoVersion = init?.result?.protocolVersion || "2025-11-25";
          }
          // Real CLIs list tools on open and cache the tool list for the handle lifetime.
          const listParams = useDiscover
            ? { _meta: { "io.modelcontextprotocol/protocolVersion": "2026-07-28", "io.modelcontextprotocol/clientInfo": { name: "fixture", version: "1" }, "io.modelcontextprotocol/clientCapabilities": {} } }
            : {};
          const listed = await mcpPost(mcpUrl, mcpToken, { jsonrpc: "2.0", id: 2, method: "tools/list", params: listParams }, protoVersion);
          cachedTools = (listed?.result?.tools || []).map((t) => t.name);
          mcpAlive = cachedTools.length > 0;
        } catch {
          mcpAlive = false;
          cachedTools = [];
        }
      }
      handles.set(p.handleId, { sessionId, mcpUrl, mcpToken, mcpAlive, protoVersion, cachedTools, useDiscover });
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          handleId: p.handleId,
          sessionId,
          runtimeId: p.runtimeId,
          capabilities: { session: {}, methods: {} },
        },
      });
      break;
    }
    case "session.input": {
      stats.inputs++;
      save();
      const h = handles.get(p.handleId);
      const prior = [...(historyBySession.get(h.sessionId) || [])];
      historyBySession.get(h.sessionId).push(String(p.text || "").trim());
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq: stats.inputs } });
      let reply = "chat-no-tools;prior=" + prior.join("|");
      if (h?.mcpAlive) {
        const callParams = h.useDiscover
          ? { name: "call_tool", arguments: { name: "ping_readonly", arguments: {} }, _meta: { "io.modelcontextprotocol/protocolVersion": "2026-07-28", "io.modelcontextprotocol/clientInfo": { name: "fixture", version: "1" }, "io.modelcontextprotocol/clientCapabilities": {} } }
          : { name: "call_tool", arguments: { name: "ping_readonly", arguments: {} } };
        const called = await mcpPost(h.mcpUrl, h.mcpToken, {
          jsonrpc: "2.0", id: 3, method: "tools/call",
          params: callParams,
        }, h.protoVersion);
        const callText = called?.result?.content?.[0]?.text || "";
        reply = "tools=" + h.cachedTools.join(",") + ";call=" + callText + ";prior=" + prior.join("|");
      }
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: h.sessionId, event: { kind: "text_delta", text: reply } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: h.sessionId, event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
      break;
    }
    case "session.close":
      stats.closes++;
      handles.delete(p.handleId);
      save();
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true, handleId: p.handleId } });
      break;
  }
});
rl.on("close", () => process.exit(0));
`
	if err := os.WriteFile(script, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	readStats := func() (s struct {
		Opens   int      `json:"opens"`
		Closes  int      `json:"closes"`
		Inputs  int      `json:"inputs"`
		Resumes []string `json:"resumes"`
	}) {
		t.Helper()
		raw, err := os.ReadFile(statsFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	a := coreEngine(t, Config{
		CLITimeout: 15 * time.Second,
		BaseEnv:    map[string]string{"PATH": os.Getenv("PATH")},
	})
	a.Catalog.SetDexOARConfig(dexoar.Config{
		ScriptPath: script,
		Env:        []string{"PATH=" + os.Getenv("PATH"), "STATS_FILE=" + statsFile},
	})
	p := ProviderSettings{ID: "dexoar-mcp", API: "oar", Command: "dex-oar", Args: "demo", Models: []string{"m1"}}
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{p})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatalf("configure failures=%+v err=%v", failures, err)
	}

	b, err := a.pinCLI(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "dex-oar", "demo"
	ref := coreCreate(t, a, "bot", coreOptions("echo"))
	hooks := fixtureCLIHooks(&b)

	runTurn := func(text string) (string, string, string) {
		t.Helper()
		existingToken := a.dexOARBridgeToken(t.Context(), ref, "dex", proxy.URL)
		bridge, revoke := cliMCP.grant(t.Context(), toolsMap, TaskContext{BotID: "bot", ConversationID: ref.ID, SourceRequestID: text}, vault.Snapshot{}, "dex", proxy.URL, dir, existingToken)
		turnBinding := b
		turnBinding.bridge = bridge
		turnHooks := hooks
		turnHooks.Revoke = revoke
		ans, fail := a.PromptCLI(t.Context(), turnBinding, CLIPrompt{
			Request: CLIRequest{
				Ref:       ref,
				Target:    &CLITarget{Model: ModelRef{Provider: p.ID, ModelID: "m1"}, Instructions: "same"},
				EntryKind: "dex.user",
				Text:      text,
			},
		}, CLIStream{}, turnHooks)
		return ans, fail, bridge.token
	}

	// Scenario 1: Empty HTTP 200 on Turn 1 (#473), then proxy recovers -> Turn 2 recovers tools, passes resume, and reads prior history.
	proxyMu.Lock()
	proxyMode = "empty200"
	failMethod = ""
	proxyMu.Unlock()
	ans1, fail1, tok1 := runTurn("turn-1-empty200")
	if fail1 != "" || !strings.HasPrefix(ans1, "chat-no-tools") || b.ExternalID != "sess-1" {
		t.Fatalf("turn 1: ans=%q fail=%q ext=%q", ans1, fail1, b.ExternalID)
	}
	// Proxy recovers.
	proxyMu.Lock()
	proxyMode = "ok"
	failMethod = ""
	proxyMu.Unlock()
	ans2, fail2, tok2 := runTurn("turn-2-after-empty200")
	if fail2 != "" || !strings.Contains(ans2, "call_tool") || !strings.Contains(ans2, "pong-readonly") {
		t.Fatalf("turn 2 did not recover Dex MCP tools after empty 200: ans=%q fail=%q", ans2, fail2)
	}
	if !strings.Contains(ans2, "turn-1-empty200") {
		t.Fatalf("turn 2 resumed session did not read prior-turn history: ans=%q", ans2)
	}
	if b.ExternalID != "sess-1" {
		t.Fatalf("turn 2 lost session history: ext=%q want sess-1", b.ExternalID)
	}
	if s := readStats(); len(s.Resumes) == 0 || s.Resumes[0] != "sess-1" {
		t.Fatalf("turn 2 did not pass resume=sess-1 to session.open: resumes=%v", s.Resumes)
	}
	if tok2 == tok1 {
		t.Fatal("turn 2 reused failed turn token instead of opening a fresh bridge")
	}

	// Scenario 2: Normal warm reuse — Turn 3 reuses the healthy warm handle without reopening.
	sBefore := readStats()
	ans3, fail3, tok3 := runTurn("turn-3-warm-reuse")
	if fail3 != "" || !strings.Contains(ans3, "pong-readonly") {
		t.Fatalf("turn 3 warm reuse failed: ans=%q fail=%q", ans3, fail3)
	}
	if tok3 != tok2 {
		t.Fatalf("turn 3 did not reuse healthy warm token")
	}
	sAfter := readStats()
	if sAfter.Opens != sBefore.Opens {
		t.Fatalf("turn 3 reopened warm handle: opens %d -> %d", sBefore.Opens, sAfter.Opens)
	}

	// Scenario 3: Auth isolation — between turns, tok3 is rejected with 401 while another active session's grant still works.
	otherBridge, revokeOther := cliMCP.grant(t.Context(), toolsMap, TaskContext{BotID: "bot", ConversationID: 9999, SourceRequestID: "other-session"}, vault.Snapshot{}, "dex", proxy.URL, dir, "")
	defer revokeOther()
	postMCP := func(token, body string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, proxy.URL, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if status := postMCP(tok3, `{}`); status != http.StatusUnauthorized {
		t.Fatalf("between-turn token status = %d, want 401", status)
	}
	// Between-turn bridge ACK must also be rejected with 401.
	ackReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, proxy.URL, strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	ackReq.Header.Set("Authorization", "Bearer "+tok3)
	ackReq.Header.Set("Content-Type", "application/json")
	ackReq.Header.Set(cliproc.CLIMCPBridgeAckHeader, "tools/list")
	ackResp, err := http.DefaultClient.Do(ackReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = ackResp.Body.Close()
	if ackResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("between-turn bridge ack status = %d, want 401", ackResp.StatusCode)
	}
	initReq := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"other","version":"1"}}}`
	if status := postMCP(otherBridge.token, initReq); status != http.StatusOK {
		t.Fatalf("other active session grant status = %d, want 200", status)
	}
	revokeOther()
	if status := postMCP(otherBridge.token, initReq); status != http.StatusUnauthorized {
		t.Fatalf("revoked other session grant status = %d, want 401", status)
	}

	// Scenario 4: Idle Stop evicts the warm handle cleanly (and concurrent eviction is safe).
	// First establish a warm handle.
	ans4, fail4, _ := runTurn("turn-4-before-stop")
	if fail4 != "" || !strings.Contains(ans4, "pong-readonly") {
		t.Fatalf("turn 4: ans=%q fail=%q", ans4, fail4)
	}
	closesBeforeStop := readStats().Closes
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			_ = a.StopSession(t.Context(), ref)
		})
	}
	wg.Wait()
	if s := readStats(); s.Closes != closesBeforeStop+1 {
		t.Fatalf("idle StopSession did not close warm handle exactly once: closes %d -> %d", closesBeforeStop, s.Closes)
	}

	// Scenario 5 & 6: HTTP 401 and transport disconnect on fresh open also evict unhealthy handles and recover.
	for _, failMode := range []string{"401", "disconnect"} {
		proxyMu.Lock()
		proxyMode = failMode
		failMethod = ""
		proxyMu.Unlock()
		ansFail, failErr, _ := runTurn("turn-fail-" + failMode)
		if failErr != "" || !strings.HasPrefix(ansFail, "chat-no-tools") {
			t.Fatalf("%s turn: ans=%q fail=%q", failMode, ansFail, failErr)
		}
		proxyMu.Lock()
		proxyMode = "ok"
		failMethod = ""
		proxyMu.Unlock()
		ansRec, recErr, _ := runTurn("turn-recover-" + failMode)
		if recErr != "" || !strings.Contains(ansRec, "pong-readonly") || !strings.Contains(ansRec, "turn-fail-"+failMode) {
			t.Fatalf("recovery after %s failed: ans=%q fail=%q", failMode, ansRec, recErr)
		}
		if b.ExternalID != "sess-1" {
			t.Fatalf("history lost after %s recovery: ext=%q", failMode, b.ExternalID)
		}
		if err := a.StopSession(t.Context(), ref); err != nil {
			t.Fatalf("StopSession after %s: %v", failMode, err)
		}
	}

	// Scenario 7: initialize succeeds on Dex, but the proxy swallows the initialize 200 response OR
	// swallows the upstream 200 tools/list response OR fails the first tools/list (empty 200, 401, disconnect).
	// The handle must NOT be cached as healthy, and the next turn must recover with history intact.
	for _, tc := range []struct {
		name       string
		mode       string
		failMethod string
	}{
		{"swallow_init", "swallow_init", ""},
		{"swallow_tools_list", "swallow_tools_list", ""},
		{"tools_list_empty200", "empty200", "tools/list"},
		{"tools_list_401", "401", "tools/list"},
		{"tools_list_disconnect", "disconnect", "tools/list"},
	} {
		proxyMu.Lock()
		proxyMode = tc.mode
		failMethod = tc.failMethod
		proxyMu.Unlock()
		ansFail, failErr, _ := runTurn("turn-fail-" + tc.name)
		if failErr != "" || !strings.HasPrefix(ansFail, "chat-no-tools") {
			t.Fatalf("%s turn: ans=%q fail=%q", tc.name, ansFail, failErr)
		}
		proxyMu.Lock()
		proxyMode = "ok"
		failMethod = ""
		proxyMu.Unlock()
		ansRec, recErr, _ := runTurn("turn-recover-" + tc.name)
		if recErr != "" || !strings.Contains(ansRec, "pong-readonly") || !strings.Contains(ansRec, "turn-fail-"+tc.name) {
			t.Fatalf("recovery after %s failed (handle was wrongly reused): ans=%q fail=%q", tc.name, ansRec, recErr)
		}
		if err := a.StopSession(t.Context(), ref); err != nil {
			t.Fatalf("StopSession after %s: %v", tc.name, err)
		}
	}

	// Verify no turn inputs were replayed (4 initial + 4 for 401/disconnect + 10 for swallow/tools_list = 18).
	if s := readStats(); s.Inputs != 18 {
		t.Fatalf("expected exactly 18 submitted inputs (no replay), got %d", s.Inputs)
	}
}

func TestUserRecoversCLIMCPOARSessionWithServerDiscover(t *testing.T) {
	t.Parallel()
	// Given a modern MCP 2026-07-28 client using server/discover + tools/list behind a proxy.
	cliMCP, err := NewCLIMCP(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	pingTool := NewContextTextTool("ping_readonly", "Read-only ping.", ObjectSchema(nil, map[string]any{}), true,
		func(context.Context, TaskContext, struct{}) (string, error) { return "pong-2026", nil })
	pingReg := pingTool.Native("bot")
	catalog := newCLITools()
	catalog.Expose(pingReg, pingTool, true)
	if err := catalog.compile(); err != nil {
		t.Fatal(err)
	}
	toolsMap := map[string]cliMCPTool{pingTool.name: catalog.tools[pingReg]}

	var proxyMu sync.Mutex
	failToolsList := true
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyMu.Lock()
		fail := failToolsList
		proxyMu.Unlock()
		if fail && r.Header.Get("Mcp-Method") == "tools/list" {
			w.WriteHeader(http.StatusOK) // empty HTTP 200 after server/discover succeeded
			return
		}
		cliMCP.ServeHTTP(w, r)
	}))
	defer proxy.Close()

	dir := t.TempDir()
	statsFile := filepath.Join(dir, "stats.json")
	script := filepath.Join(dir, "discover-helper.mjs")
	src := `
import fs from "node:fs";
import readline from "node:readline";
const statsFile = process.env.STATS_FILE;
const stats = { opens: 0, resumes: [] };
const save = () => fs.writeFileSync(statsFile, JSON.stringify(stats));
save();

const meta = {
  "io.modelcontextprotocol/protocolVersion": "2026-07-28",
  "io.modelcontextprotocol/clientInfo": { name: "fixture", version: "1" },
  "io.modelcontextprotocol/clientCapabilities": {},
};
async function mcpPost(url, token, body) {
  const headers = {
    "Authorization": "Bearer " + token,
    "Accept": "application/json, text/event-stream",
    "Content-Type": "application/json",
    "MCP-Protocol-Version": "2026-07-28",
    "Mcp-Method": body.method,
  };
  if (body.method === "tools/call") headers["Mcp-Name"] = body.params.name;
  const resp = await fetch(url, { method: "POST", headers, body: JSON.stringify(body) });
  const text = await resp.text();
  if (!resp.ok || !text.trim()) throw new Error("mcp failed");
  return JSON.parse(text);
}

const handles = new Map();
const historyBySession = new Map();
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
rl.on("line", async (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  switch (req.method) {
    case "runtime.installation":
      send({ jsonrpc: "2.0", id: req.id, result: [{ runtimeId: p.runtimeId, installation: { kind: "available", version: "1.0" }, capabilities: { mcpTransports: ["stdio"] } }] });
      break;
    case "session.open": {
      stats.opens++;
      if (p.resume) stats.resumes.push(p.resume);
      save();
      const sessionId = p.resume || ("disc-sess-" + stats.opens);
      if (!historyBySession.has(sessionId)) historyBySession.set(sessionId, []);
      const dexServer = Array.isArray(p.mcpServers) ? p.mcpServers.find((s) => s.name === "dex") : null;
      const mcpUrl = dexServer?.env?.DEX_MCP_URL || "";
      const mcpToken = dexServer?.env?.DEX_MCP_TOKEN || "";
      let mcpAlive = false;
      try {
        await mcpPost(mcpUrl, mcpToken, { jsonrpc: "2.0", id: 1, method: "server/discover", params: { _meta: meta } });
        const listed = await mcpPost(mcpUrl, mcpToken, { jsonrpc: "2.0", id: 2, method: "tools/list", params: { _meta: meta } });
        mcpAlive = (listed?.result?.tools || []).length > 0;
      } catch {
        mcpAlive = false;
      }
      handles.set(p.handleId, { sessionId, mcpUrl, mcpToken, mcpAlive });
      send({ jsonrpc: "2.0", id: req.id, result: { handleId: p.handleId, sessionId, runtimeId: p.runtimeId, capabilities: { session: {}, methods: {} } } });
      break;
    }
    case "session.input": {
      const h = handles.get(p.handleId);
      const prior = [...(historyBySession.get(h.sessionId) || [])];
      historyBySession.get(h.sessionId).push(String(p.text || "").trim());
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq: 1 } });
      let reply = "chat-no-tools;prior=" + prior.join("|");
      if (h?.mcpAlive) {
        const called = await mcpPost(h.mcpUrl, h.mcpToken, {
          jsonrpc: "2.0", id: 3, method: "tools/call",
          params: { name: "call_tool", arguments: { name: "ping_readonly", arguments: {} }, _meta: meta },
        });
        reply = "call=" + (called?.result?.content?.[0]?.text || "") + ";prior=" + prior.join("|");
      }
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: h.sessionId, event: { kind: "text_delta", text: reply } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: h.sessionId, event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
      break;
    }
    case "session.close":
      handles.delete(p.handleId);
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true, handleId: p.handleId } });
      break;
  }
});
rl.on("close", () => process.exit(0));
`
	if err := os.WriteFile(script, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	readStats := func() (s struct {
		Opens   int      `json:"opens"`
		Resumes []string `json:"resumes"`
	}) {
		t.Helper()
		raw, err := os.ReadFile(statsFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	a := coreEngine(t, Config{CLITimeout: 15 * time.Second, BaseEnv: map[string]string{"PATH": os.Getenv("PATH")}})
	a.Catalog.SetDexOARConfig(dexoar.Config{ScriptPath: script, Env: []string{"PATH=" + os.Getenv("PATH"), "STATS_FILE=" + statsFile}})
	p := ProviderSettings{ID: "dexoar-disc", API: "oar", Command: "dex-oar", Args: "demo", Models: []string{"m1"}}
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{p})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatalf("configure failures=%+v err=%v", failures, err)
	}
	b, err := a.pinCLI(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "dex-oar", "demo"
	ref := coreCreate(t, a, "bot", coreOptions("echo"))
	hooks := fixtureCLIHooks(&b)

	runTurn := func(text string) (string, string) {
		t.Helper()
		existingToken := a.dexOARBridgeToken(t.Context(), ref, "dex", proxy.URL)
		bridge, revoke := cliMCP.grant(t.Context(), toolsMap, TaskContext{BotID: "bot", ConversationID: ref.ID, SourceRequestID: text}, vault.Snapshot{}, "dex", proxy.URL, dir, existingToken)
		turnBinding := b
		turnBinding.bridge = bridge
		turnHooks := hooks
		turnHooks.Revoke = revoke
		return a.PromptCLI(t.Context(), turnBinding, CLIPrompt{
			Request: CLIRequest{
				Ref:       ref,
				Target:    &CLITarget{Model: ModelRef{Provider: p.ID, ModelID: "m1"}, Instructions: "same"},
				EntryKind: "dex.user",
				Text:      text,
			},
		}, CLIStream{}, turnHooks)
	}

	// Turn 1: server/discover succeeds, tools/list gets empty 200 -> handle evicted.
	ans1, fail1 := runTurn("discover-turn-1")
	if fail1 != "" || !strings.HasPrefix(ans1, "chat-no-tools") {
		t.Fatalf("turn 1: ans=%q fail=%q", ans1, fail1)
	}
	// Turn 2: proxy recovers -> resumes with history and recovers tools.
	proxyMu.Lock()
	failToolsList = false
	proxyMu.Unlock()
	ans2, fail2 := runTurn("discover-turn-2")
	if fail2 != "" || !strings.Contains(ans2, "call=pong-2026") || !strings.Contains(ans2, "discover-turn-1") {
		t.Fatalf("turn 2 did not recover with server/discover: ans=%q fail=%q", ans2, fail2)
	}
	s2 := readStats()
	if s2.Opens != 2 || len(s2.Resumes) != 1 || s2.Resumes[0] != "disc-sess-1" {
		t.Fatalf("unexpected open/resume stats after recovery: %+v", s2)
	}
	// Turn 3: healthy warm handle is reused without reopening.
	ans3, fail3 := runTurn("discover-turn-3")
	if fail3 != "" || !strings.Contains(ans3, "call=pong-2026") || !strings.Contains(ans3, "discover-turn-2") {
		t.Fatalf("turn 3 warm reuse failed: ans=%q fail=%q", ans3, fail3)
	}
	if s3 := readStats(); s3.Opens != s2.Opens {
		t.Fatalf("turn 3 reopened healthy server/discover handle: opens %d -> %d", s2.Opens, s3.Opens)
	}
}

func TestStopSessionPreventsInFlightHandleReturnToPoolAndPreservesNewHandle(t *testing.T) {
	t.Parallel()
	pool := newDexOARPool()
	ref := Ref{BotID: "bot", ID: 42}

	var h1Closes int
	var closeMu sync.Mutex
	h1 := &dexOARHandle{
		fp:       dexOARFingerprint{providerID: "p1", externalID: "s1"},
		mcpReady: true,
		cleanup: func() {
			closeMu.Lock()
			h1Closes++
			closeMu.Unlock()
		},
	}
	if !pool.registerActive(t.Context(), ref, h1) {
		t.Fatal("registerActive h1 failed")
	}

	// Simulate Stop arriving after turn_ended while h1 is still active (before releaseIdle).
	// Concurrent Stops must NOT close the in-use handle early.
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			pool.evictIdle(t.Context(), ref)
		})
	}
	wg.Wait()

	closeMu.Lock()
	earlyCloses := h1Closes
	closeMu.Unlock()
	if earlyCloses != 0 {
		t.Fatalf("Stop closed in-use handle early: closes=%d", earlyCloses)
	}

	// Now the finishing turn calls releaseIdle; h1 must be closed instead of returning to idle pool.
	pool.releaseIdle(t.Context(), ref, h1)

	closeMu.Lock()
	afterReleaseCloses := h1Closes
	closeMu.Unlock()
	if afterReleaseCloses != 1 {
		t.Fatalf("stopped in-flight handle was not closed on releaseIdle: closes=%d", afterReleaseCloses)
	}
	if _, _, ok := pool.lookup(ref); ok {
		t.Fatal("stopped in-flight handle returned to pool instead of being evicted")
	}

	// A subsequent new handle for the same session must not be harmed by the earlier Stop.
	var h2Closes int
	h2 := &dexOARHandle{
		fp:       dexOARFingerprint{providerID: "p1", externalID: "s1"},
		mcpReady: true,
		cleanup: func() {
			closeMu.Lock()
			h2Closes++
			closeMu.Unlock()
		},
	}
	if !pool.registerActive(t.Context(), ref, h2) {
		t.Fatal("registerActive h2 failed")
	}
	pool.releaseIdle(t.Context(), ref, h2)
	got, active, ok := pool.lookup(ref)
	if !ok || active || got != h2 {
		t.Fatalf("new handle h2 was affected by prior Stop: ok=%v active=%v same=%v", ok, active, got == h2)
	}
	closeMu.Lock()
	c2 := h2Closes
	closeMu.Unlock()
	if c2 != 0 {
		t.Fatalf("new handle h2 closed unexpectedly: closes=%d", c2)
	}
	pool.closeAll(t.Context())
}

func TestStopSessionDropsQueuedSummariesBeforeSlowCloseAndCleansUpOnError(t *testing.T) {
	t.Parallel()
	a := coreEngine(t, Config{})
	ref := coreCreate(t, a, "bot", coreOptions("echo"))
	pool := a.dexOARPool()

	// Case 1: Slow CloseSession exceeds StopSession's context budget.
	// dropQueuedSummaries must run before eviction so StopSession does not fail with DeadlineExceeded.
	var slowClosed bool
	var mu sync.Mutex
	slowHandle := &dexOARHandle{
		fp:       dexOARFingerprint{providerID: "p1", externalID: "s1"},
		mcpReady: true,
		cleanup: func() {
			time.Sleep(350 * time.Millisecond)
			mu.Lock()
			slowClosed = true
			mu.Unlock()
		},
	}
	if !pool.registerActive(t.Context(), ref, slowHandle) {
		t.Fatal("registerActive slowHandle failed")
	}
	pool.releaseIdle(t.Context(), ref, slowHandle)

	stopCtx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if err := a.StopSession(stopCtx, ref); err != nil {
		t.Fatalf("StopSession failed when CloseSession was slow (budget exhausted before dropQueuedSummaries): %v", err)
	}
	mu.Lock()
	closed1 := slowClosed
	mu.Unlock()
	if !closed1 {
		t.Fatal("slow idle handle was not closed during StopSession")
	}
	if _, _, ok := pool.lookup(ref); ok {
		t.Fatal("slow idle handle still in pool after StopSession")
	}

	// Case 2: Even when an earlier StopSession step fails (e.g. canceled ctx), the idle handle must still be evicted.
	var errClosed bool
	errHandle := &dexOARHandle{
		fp:       dexOARFingerprint{providerID: "p1", externalID: "s2"},
		mcpReady: true,
		cleanup: func() {
			mu.Lock()
			errClosed = true
			mu.Unlock()
		},
	}
	if !pool.registerActive(t.Context(), ref, errHandle) {
		t.Fatal("registerActive errHandle failed")
	}
	pool.releaseIdle(t.Context(), ref, errHandle)

	canceledCtx, cancelNow := context.WithCancel(t.Context())
	cancelNow()
	if err := a.StopSession(canceledCtx, ref); err == nil {
		t.Fatal("expected error from StopSession with canceled context")
	}
	mu.Lock()
	closed2 := errClosed
	mu.Unlock()
	if !closed2 {
		t.Fatal("idle handle was not cleaned up when StopSession failed")
	}
	if _, _, ok := pool.lookup(ref); ok {
		t.Fatal("idle handle remained in pool after StopSession error")
	}
}

func TestUserReusesWarmHandleOnPlainChatWhenBridgeAcksToolsList(t *testing.T) {
	t.Parallel()
	// Given a CLIMCP handler and a bridge-backed OAR session that performs initialize + tools/list +
	// X-Dex-MCP-Bridge-Ack: tools/list on session.open, but does NOT execute tools/call during Turn 1
	// (plain text chat). The warm handle must still be reused on Turn 2 without reopening.
	cliMCP, err := NewCLIMCP(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	pingTool := NewContextTextTool("ping_readonly", "Read-only ping.", ObjectSchema(nil, map[string]any{}), true,
		func(context.Context, TaskContext, struct{}) (string, error) { return "pong-ack", nil })
	pingReg := pingTool.Native("bot")
	catalog := newCLITools()
	catalog.Expose(pingReg, pingTool, true)
	if err := catalog.compile(); err != nil {
		t.Fatal(err)
	}
	toolsMap := map[string]cliMCPTool{pingTool.name: catalog.tools[pingReg]}

	server := httptest.NewServer(cliMCP)
	defer server.Close()

	dir := t.TempDir()
	statsFile := filepath.Join(dir, "stats.json")
	script := filepath.Join(dir, "ack-reuse-helper.mjs")
	src := `
import fs from "node:fs";
import readline from "node:readline";
const statsFile = process.env.STATS_FILE;
const stats = { opens: 0 };
const save = () => fs.writeFileSync(statsFile, JSON.stringify(stats));
save();

async function mcpPost(url, token, body, extraHeaders = {}) {
  const headers = {
    "Authorization": "Bearer " + token,
    "Accept": "application/json, text/event-stream",
    "Content-Type": "application/json",
    ...extraHeaders,
  };
  if (body?.method) headers["Mcp-Method"] = body.method;
  const resp = await fetch(url, { method: "POST", headers, body: JSON.stringify(body) });
  if (resp.status === 204) return null;
  const text = await resp.text();
  if (!resp.ok || !text.trim()) throw new Error("mcp failed");
  return JSON.parse(text);
}

const handles = new Map();
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
rl.on("line", async (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  switch (req.method) {
    case "runtime.installation":
      send({ jsonrpc: "2.0", id: req.id, result: [{ runtimeId: p.runtimeId, installation: { kind: "available", version: "1.0" }, capabilities: { mcpTransports: ["stdio"] } }] });
      break;
    case "session.open": {
      stats.opens++;
      save();
      const sessionId = p.resume || ("ack-sess-" + stats.opens);
      const dexServer = Array.isArray(p.mcpServers) ? p.mcpServers.find((s) => s.name === "dex") : null;
      const mcpUrl = dexServer?.env?.DEX_MCP_URL || "";
      const mcpToken = dexServer?.env?.DEX_MCP_TOKEN || "";
      const init = await mcpPost(mcpUrl, mcpToken, {
        jsonrpc: "2.0", id: 1, method: "initialize",
        params: { protocolVersion: "2025-11-25", capabilities: {}, clientInfo: { name: "fixture", version: "1" } },
      });
      const proto = init?.result?.protocolVersion || "2025-11-25";
      await mcpPost(mcpUrl, mcpToken, { jsonrpc: "2.0", id: 2, method: "tools/list", params: {} }, { "MCP-Protocol-Version": proto });
      // Bridge sends X-Dex-MCP-Bridge-Ack after receiving a valid tools/list JSON-RPC result.
      await mcpPost(mcpUrl, mcpToken, {}, { "X-Dex-MCP-Bridge-Ack": "tools/list" });
      handles.set(p.handleId, { sessionId });
      send({ jsonrpc: "2.0", id: req.id, result: { handleId: p.handleId, sessionId, runtimeId: p.runtimeId, capabilities: { session: {}, methods: {} } } });
      break;
    }
    case "session.input": {
      const h = handles.get(p.handleId);
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq: 1 } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: h.sessionId, event: { kind: "text_delta", text: "plain-chat-ok" } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: h.sessionId, event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
      break;
    }
    case "session.close":
      handles.delete(p.handleId);
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true, handleId: p.handleId } });
      break;
  }
});
rl.on("close", () => process.exit(0));
`
	if err := os.WriteFile(script, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	readOpens := func() int {
		t.Helper()
		raw, err := os.ReadFile(statsFile)
		if err != nil {
			t.Fatal(err)
		}
		var s struct {
			Opens int `json:"opens"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return s.Opens
	}

	a := coreEngine(t, Config{CLITimeout: 15 * time.Second, BaseEnv: map[string]string{"PATH": os.Getenv("PATH")}})
	a.Catalog.SetDexOARConfig(dexoar.Config{ScriptPath: script, Env: []string{"PATH=" + os.Getenv("PATH"), "STATS_FILE=" + statsFile}})
	p := ProviderSettings{ID: "dexoar-ack", API: "oar", Command: "dex-oar", Args: "demo", Models: []string{"m1"}}
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{p})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatalf("configure failures=%+v err=%v", failures, err)
	}
	b, err := a.pinCLI(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "dex-oar", "demo"
	ref := coreCreate(t, a, "bot", coreOptions("echo"))
	hooks := fixtureCLIHooks(&b)

	runTurn := func(text string) (string, string, string) {
		t.Helper()
		existingToken := a.dexOARBridgeToken(t.Context(), ref, "dex", server.URL)
		bridge, revoke := cliMCP.grant(t.Context(), toolsMap, TaskContext{BotID: "bot", ConversationID: ref.ID, SourceRequestID: text}, vault.Snapshot{}, "dex", server.URL, dir, existingToken)
		turnBinding := b
		turnBinding.bridge = bridge
		turnHooks := hooks
		turnHooks.Revoke = revoke
		ans, fail := a.PromptCLI(t.Context(), turnBinding, CLIPrompt{
			Request: CLIRequest{
				Ref:       ref,
				Target:    &CLITarget{Model: ModelRef{Provider: p.ID, ModelID: "m1"}, Instructions: "same"},
				EntryKind: "dex.user",
				Text:      text,
			},
		}, CLIStream{}, turnHooks)
		return ans, fail, bridge.token
	}

	ans1, fail1, tok1 := runTurn("plain-chat-1")
	if fail1 != "" || ans1 != "plain-chat-ok" {
		t.Fatalf("turn 1: ans=%q fail=%q", ans1, fail1)
	}
	ans2, fail2, tok2 := runTurn("plain-chat-2")
	if fail2 != "" || ans2 != "plain-chat-ok" {
		t.Fatalf("turn 2: ans=%q fail=%q", ans2, fail2)
	}
	if tok2 != tok1 {
		t.Fatal("turn 2 did not reuse warm bridge token after plain-chat tools/list ack")
	}
	if opens := readOpens(); opens != 1 {
		t.Fatalf("expected warm handle reuse (1 open) on plain chat after tools/list ack, got %d opens", opens)
	}
}
