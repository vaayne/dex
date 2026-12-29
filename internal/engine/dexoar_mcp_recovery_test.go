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
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyMu.Lock()
		m := proxyMode
		proxyMu.Unlock()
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
  if (protoVersion) headers["MCP-Protocol-Version"] = protoVersion;
  const resp = await fetch(url, { method: "POST", headers, body: JSON.stringify(body) });
  const text = await resp.text();
  if (!resp.ok || !text.trim()) {
    throw new Error("mcp status=" + resp.status + " empty=" + (!text.trim()));
  }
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
      const dexServer = Array.isArray(p.mcpServers) ? p.mcpServers.find((s) => s.name === "dex") : null;
      const mcpUrl = dexServer?.env?.DEX_MCP_URL || "";
      const mcpToken = dexServer?.env?.DEX_MCP_TOKEN || "";
      let mcpAlive = false;
      let protoVersion = "";
      if (mcpUrl && mcpToken) {
        try {
          const init = await mcpPost(mcpUrl, mcpToken, {
            jsonrpc: "2.0", id: 1, method: "initialize",
            params: { protocolVersion: "2025-11-25", capabilities: {}, clientInfo: { name: "fixture", version: "1" } },
          });
          protoVersion = init?.result?.protocolVersion || "2025-11-25";
          mcpAlive = true;
        } catch {
          mcpAlive = false;
        }
      }
      handles.set(p.handleId, { sessionId, mcpUrl, mcpToken, mcpAlive, protoVersion });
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
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq: stats.inputs } });
      let reply = "chat-no-tools";
      if (h?.mcpAlive) {
        const listed = await mcpPost(h.mcpUrl, h.mcpToken, { jsonrpc: "2.0", id: 2, method: "tools/list", params: {} }, h.protoVersion);
        const toolNames = (listed?.result?.tools || []).map((t) => t.name);
        const called = await mcpPost(h.mcpUrl, h.mcpToken, {
          jsonrpc: "2.0", id: 3, method: "tools/call",
          params: { name: "call_tool", arguments: { name: "ping_readonly", arguments: {} } },
        }, h.protoVersion);
        const callText = called?.result?.content?.[0]?.text || "";
        reply = "tools=" + toolNames.join(",") + ";call=" + callText;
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
		existingToken := a.dexOARBridgeToken(ref, "dex", proxy.URL)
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

	// Scenario 1: Empty HTTP 200 on Turn 1 (#473), then proxy recovers -> Turn 2 recovers tools & preserves session ID.
	proxyMu.Lock()
	proxyMode = "empty200"
	proxyMu.Unlock()
	ans1, fail1, tok1 := runTurn("turn-1-empty200")
	if fail1 != "" || ans1 != "chat-no-tools" || b.ExternalID != "sess-1" {
		t.Fatalf("turn 1: ans=%q fail=%q ext=%q", ans1, fail1, b.ExternalID)
	}
	// Proxy recovers.
	proxyMu.Lock()
	proxyMode = "ok"
	proxyMu.Unlock()
	ans2, fail2, tok2 := runTurn("turn-2-after-empty200")
	if fail2 != "" || !strings.Contains(ans2, "call_tool") || !strings.Contains(ans2, "pong-readonly") {
		t.Fatalf("turn 2 did not recover Dex MCP tools after empty 200: ans=%q fail=%q", ans2, fail2)
	}
	if b.ExternalID != "sess-1" {
		t.Fatalf("turn 2 lost session history: ext=%q want sess-1", b.ExternalID)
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
		proxyMu.Unlock()
		ansFail, failErr, _ := runTurn("turn-fail-" + failMode)
		if failErr != "" || ansFail != "chat-no-tools" {
			t.Fatalf("%s turn: ans=%q fail=%q", failMode, ansFail, failErr)
		}
		proxyMu.Lock()
		proxyMode = "ok"
		proxyMu.Unlock()
		ansRec, recErr, _ := runTurn("turn-recover-" + failMode)
		if recErr != "" || !strings.Contains(ansRec, "pong-readonly") {
			t.Fatalf("recovery after %s failed: ans=%q fail=%q", failMode, ansRec, recErr)
		}
		if b.ExternalID != "sess-1" {
			t.Fatalf("history lost after %s recovery: ext=%q", failMode, b.ExternalID)
		}
		if err := a.StopSession(t.Context(), ref); err != nil {
			t.Fatalf("StopSession after %s: %v", failMode, err)
		}
	}

	// Verify no turn inputs were replayed.
	if s := readStats(); s.Inputs != 8 {
		t.Fatalf("expected exactly 8 submitted inputs (no replay), got %d", s.Inputs)
	}
}
