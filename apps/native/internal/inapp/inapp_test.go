package inapp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"uuid"

	"github.com/vaayne/dex/apps/native/internal/bridge"
	"github.com/vaayne/dex/internal/cliproc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/mcptest"
)

func TestUserOpensLocalWorkspaceWithoutAServer(t *testing.T) {
	t.Parallel()
	// Given an isolated data directory, start the runtime without a listener.
	cfg := Config{DataDir: t.TempDir(), Version: "local-test", Mobile: true}
	instance, err := Start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})

	if other, err := Start(t.Context(), cfg); err == nil {
		_ = other.Close()
		t.Fatal("a second runtime opened the same workspace")
	}

	// When the caller requests health and the workspace, both are available without sign-in.
	for _, check := range []struct{ path, contentType, body string }{
		{"/api/health", "application/json", "local-test"},
		{"/", "text/html", `id="root"`},
	} {
		w := httptest.NewRecorder()
		instance.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, check.path, nil))
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), check.contentType) || !strings.Contains(w.Body.String(), check.body) {
			t.Errorf("GET %s: status %d, type %q, want %q in body", check.path, w.Code, w.Header().Get("Content-Type"), check.body)
		}
	}

	// A caller outside the native bridge cannot bypass cross-origin protection.
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/tasks", nil)
	request.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	instance.Handler().ServeHTTP(w, request)
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-site POST: status %d, want %d", w.Code, http.StatusForbidden)
	}
}

func TestUserCallsDexToolsFromTheDesktopWorkspace(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	rt := startWorkspace(t, Config{DataDir: dataDir})
	if origin := rt.OAuthOrigin(); origin != "" {
		t.Fatalf("desktop startup opened an OAuth relay at %q", origin)
	}
	if rt.mcpServer == nil || rt.mcpListener == nil {
		t.Fatal("Desktop did not start the MCP listener")
	}
	endpoint := "http://" + rt.mcpServer.Addr + engine.CLIMCPPath
	client := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(client.CloseIdleConnections)
	post := func(target, token string, want int) {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, target, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		request.Header.Set("MCP-Protocol-Version", "2025-11-25")
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		reply, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("POST %s: status %d, want %d, body %q, error %v", target, resp.StatusCode, want, reply, err)
		}
	}
	host, _, err := net.SplitHostPort(rt.mcpServer.Addr)
	if err != nil || host != "127.0.0.1" {
		t.Fatalf("unexpected MCP address: %q", rt.mcpServer.Addr)
	}
	post(endpoint, "", http.StatusUnauthorized)
	post(endpoint, cliproc.CLIMCPTokenPrefix+"invalid", http.StatusUnauthorized)
	servers, _ := holdWorkspaceCLITurn(t, rt)
	if err := os.WriteFile(filepath.Join(dataDir, "memory", "native-note.txt"), []byte("loopback tool result"), 0o600); err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || !slices.Equal(servers[0].Args, []string{cliproc.CLIMCPBridge}) {
		t.Fatal("the CLI did not receive the Dex stdio bridge")
	}
	url, token := servers[0].Env["DEX_MCP_URL"], servers[0].Env["DEX_MCP_TOKEN"]
	if url != endpoint || !strings.HasPrefix(token, cliproc.CLIMCPTokenPrefix) {
		t.Fatalf("unexpected CLI bridge endpoint %q or missing token", url)
	}
	for _, path := range []string{"/", "/api/settings", "/api/cli%2Fmcp", "/api%2Fcli/mcp", engine.CLIMCPPath + "/", engine.CLIMCPPath + "/extra"} {
		post("http://"+rt.mcpServer.Addr+path, token, http.StatusNotFound)
	}
	const calls = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"native-fixture","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"call_tool","arguments":{"name":"memory_read","arguments":{"path":"native-note.txt"}}}}
`
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var output strings.Builder
	if err := cliproc.RunCLIMCPBridge(ctx, strings.NewReader(calls), &output, url, token); err != nil {
		t.Fatal(err)
	}
	var result struct {
		ID     int `json:"id"`
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	var found bool
	for line := range strings.SplitSeq(strings.TrimSpace(output.String()), "\n") {
		var msg struct {
			ID     int `json:"id"`
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("invalid CLI MCP reply %q: %v", line, err)
		}
		if msg.ID == 2 {
			result = msg
			found = true
			break
		}
	}
	if !found || result.Result.IsError || len(result.Result.Content) != 1 || result.Result.Content[0].Text != "loopback tool result" {
		t.Fatalf("CLI MCP read did not return the workspace note: %s", output.String())
	}
	// Close while the fixture CLI still holds the active turn.
	started := time.Now()
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed >= 5*time.Second {
		t.Fatalf("closing an active CLI turn took %v", elapsed)
	}
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(t.Context(), "tcp", rt.mcpServer.Addr)
	if err == nil {
		_ = conn.Close()
		t.Fatal("the MCP socket still accepts connections after Close")
	}
}

func TestUserKeepsMobileWorkspaceOffTheNetwork(t *testing.T) {
	t.Parallel()
	rt := startWorkspace(t, Config{DataDir: t.TempDir(), Mobile: true})
	if rt.mcpServer != nil || rt.mcpListener != nil || rt.OAuthOrigin() != "" {
		t.Fatal("Mobile started a TCP listener")
	}
	servers, release := holdWorkspaceCLITurn(t, rt)
	if len(servers) != 0 {
		t.Fatal("Mobile advertised a CLI MCP server")
	}
	release()
}

func TestUserCompletesLocalMcpOAuthWhenAnotherStartFails(t *testing.T) {
	t.Parallel()
	// Given a mobile workspace with one working provider and one blocked discovery.
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/mcp" {
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(bad.Close)
	provider := localOAuthProvider(t)
	rt := startWorkspace(t, Config{DataDir: t.TempDir(), Mobile: true})
	t.Cleanup(unblock)
	if origin := rt.OAuthOrigin(); origin != "" {
		t.Fatalf("mobile startup opened an OAuth relay at %q", origin)
	}
	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
		req.Host = bridge.LocalHost
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		rt.Handler().ServeHTTP(res, req)
		return res
	}
	const sharedMCP = "/api/integrations/mcp"
	for name, endpoint := range map[string]string{"broken": bad.URL, "working": provider} {
		res := post(sharedMCP, fmt.Sprintf(`{"name":%q,"url":%q,"oauth":{"clientId":"local-app"}}`, name, endpoint+"/mcp"))
		if res.Code != http.StatusCreated {
			t.Fatalf("add %s: %d %s", name, res.Code, res.Body)
		}
	}

	// When A opens the relay, B must reuse it, with its own ticket and nonce.
	failed := make(chan *httptest.ResponseRecorder, 1)
	go func() { failed <- post(sharedMCP+"/broken/oauth", `{"native":true}`) }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the first OAuth start never reached discovery")
	}
	origin := rt.OAuthOrigin()
	if !strings.HasPrefix(origin, "http://127.0.0.1:") {
		t.Fatalf("relay origin = %q, want loopback", origin)
	}
	res := post(sharedMCP+"/working/oauth", `{"native":true}`)
	var out struct {
		URL   string `json:"nativeStartUrl"`
		Nonce string `json:"nativeNonce"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil || res.Code != http.StatusOK || !strings.HasPrefix(out.URL, origin+"/mcp/oauth/start?ticket=") || out.Nonce == "" || res.Header().Get("Set-Cookie") != "" {
		t.Fatalf("second OAuth start: %d %s (%v)", res.Code, res.Body, err)
	}
	unblock()
	select {
	case result := <-failed:
		if result.Code != http.StatusBadRequest {
			t.Fatalf("first OAuth start: %d %s", result.Code, result.Body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the first OAuth start did not fail after release")
	}

	// Then the browser can follow all redirects after A has failed.
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	browser := &http.Client{Jar: jar, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(browser.CloseIdleConnections)
	request := func(method, target string, want int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := browser.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != want {
			body, _ := io.ReadAll(response.Body)
			t.Fatalf("%s %s: status %d, want %d: %s", method, req.URL.Path, response.StatusCode, want, body)
		}
		return response.Header.Get("Location")
	}
	for _, path := range []string{"/", "/api/health", "/api/settings", "/mcp/oauth/%73tart"} {
		request(http.MethodGet, origin+path, http.StatusNotFound)
	}
	request(http.MethodPost, out.URL, http.StatusNotFound)
	request(http.MethodHead, out.URL, http.StatusNotFound)
	providerURL := request(http.MethodGet, out.URL, http.StatusFound)
	callback := request(http.MethodGet, providerURL, http.StatusFound)
	if !strings.HasPrefix(callback, origin+"/mcp/oauth/callback?") {
		t.Fatalf("provider callback = %q, want a loopback redirect", callback)
	}
	if location := request(http.MethodGet, callback, http.StatusSeeOther); location != "dex-workspace:/mcp/oauth/callback?nonce="+url.QueryEscape(out.Nonce)+"&status=ok" {
		t.Fatalf("native callback = %q", location)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if origin := rt.OAuthOrigin(); origin != "" {
		t.Fatalf("closed workspace still reports relay at %q", origin)
	}
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(t.Context(), "tcp", strings.TrimPrefix(origin, "http://"))
	if err == nil {
		_ = conn.Close()
		t.Fatal("the OAuth relay socket still accepts connections after Close")
	}
}

func localOAuthProvider(t *testing.T) string {
	t.Helper()
	var challenge atomic.Value
	var origin string
	mcp := &mcptest.Server{Dir: t.TempDir()}
	mux := http.NewServeMux()
	respond := func(w http.ResponseWriter, value map[string]any) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.MarshalWrite(w, value); err != nil {
			t.Error(err)
		}
	}
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer local-test-token" {
			mcp.ServeHTTP(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+origin+`/resource"`)
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/resource", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, map[string]any{"resource": origin + "/mcp", "authorization_servers": []string{origin}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, map[string]any{
			"issuer": origin, "authorization_endpoint": origin + "/authorize", "token_endpoint": origin + "/token",
			"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"},
			"token_endpoint_auth_methods_supported": []string{"none"},
		})
	})
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		challenge.Store(q.Get("code_challenge"))
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"code": {"fixture-code"}, "state": {q.Get("state")}}.Encode(), http.StatusFound)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		hash := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if r.Form.Get("code") != "fixture-code" || r.Form.Get("client_id") != "local-app" || base64.RawURLEncoding.EncodeToString(hash[:]) != challenge.Load() {
			t.Error("token exchange did not match the authorization request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		respond(w, map[string]any{"access_token": "local-test-token", "token_type": "Bearer", "expires_in": 3600})
	})
	provider := httptest.NewUnstartedServer(mux)
	origin = "http://" + provider.Listener.Addr().String()
	provider.Start()
	t.Cleanup(provider.Close)
	return origin
}

func startWorkspace(t *testing.T, cfg Config) *Runtime {
	t.Helper()
	rt, err := Start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	})
	return rt
}

// The dex-oar fixture records MCP setup and holds the turn on a FIFO without blocking readline
// or libuv worker threads (which would delay process.exit(0) on macOS until SIGTERM).
const workspaceDexOARTemplate = `import fs from "node:fs";
import readline from "node:readline";

const activeFile = %s;
const fifoPath = %s;
const sessions = new Map();

function send(obj) {
  process.stdout.write(JSON.stringify(obj) + "\n");
}

function stopWatcher(active) {
  if (active.timer !== null) {
    clearInterval(active.timer);
    active.timer = null;
  }
  if (active.fd !== null) {
    try {
      fs.closeSync(active.fd);
    } catch {}
    active.fd = null;
  }
}

function releaseSession(active, outcome) {
  if (active.done) return;
  active.done = true;
  stopWatcher(active);
  send({
    jsonrpc: "2.0",
    method: "session.event",
    params: {
      handleId: active.handleId,
      sessionId: active.sessionId,
      event: { kind: "turn_ended", outcome },
    },
  });
}

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on("line", (line) => {
  const trimmed = line.trim();
  if (!trimmed) return;
  const req = JSON.parse(trimmed);
  const p = req.params ?? {};

  switch (req.method) {
    case "ping":
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true, nodeVersion: process.version, oarVersion: "fixture", runtimes: ["demo"] } });
      return;

    case "runtime.installation":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: [{ runtimeId: p.runtimeId || "demo", installation: { kind: "available" }, capabilities: { mcpTransports: ["stdio"] } }],
      });
      return;

    case "runtime.models":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: { runtimeId: p.runtimeId || "demo", models: { kind: "ok", models: [{ id: "default" }] } },
      });
      return;

    case "session.open":
      sessions.set(p.handleId, {
        handleId: p.handleId,
        sessionId: "fixture",
        mcpServers: p.mcpServers ?? [],
        fd: null,
        timer: null,
        done: false,
      });
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          handleId: p.handleId,
          sessionId: "fixture",
          runtimeId: p.runtimeId || "demo",
          capabilities: { session: {}, declared: { mcpTransports: ["stdio"] }, methods: {} },
        },
      });
      return;

    case "session.input": {
      const active = sessions.get(p.handleId);
      if (!active) {
        send({ jsonrpc: "2.0", id: req.id, error: { code: -32000, message: "session not found" } });
        return;
      }
      stopWatcher(active);
      active.done = false;
      fs.writeFileSync(activeFile, JSON.stringify(active.mcpServers));
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted" } });
      const fd = fs.openSync(fifoPath, fs.constants.O_RDONLY | fs.constants.O_NONBLOCK);
      const buf = Buffer.alloc(64);
      active.fd = fd;
      active.timer = setInterval(() => {
        try {
          const n = fs.readSync(fd, buf, 0, buf.length, null);
          if (n > 0) {
            releaseSession(active, { kind: "completed" });
          }
        } catch (e) {
          if (e.code !== "EAGAIN") {
            releaseSession(active, { kind: "completed" });
          }
        }
      }, 20);
      return;
    }

    case "session.abort": {
      const active = sessions.get(p.handleId);
      if (active) {
        releaseSession(active, { kind: "aborted", reason: "aborted" });
      }
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted" } });
      return;
    }

    case "session.close": {
      const active = sessions.get(p.handleId);
      if (active) {
        releaseSession(active, { kind: "aborted", reason: "aborted" });
        sessions.delete(p.handleId);
      }
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true } });
      return;
    }

    default:
      send({ jsonrpc: "2.0", id: req.id, error: { code: -32601, message: "unknown method: " + req.method } });
  }
});
rl.on("close", () => {
  for (const active of sessions.values()) {
    stopWatcher(active);
  }
  process.exit(0);
});
`

type workspaceServer struct {
	Args []string
	Env  map[string]string
}

func holdWorkspaceCLITurn(t *testing.T, rt *Runtime) ([]workspaceServer, func()) {
	t.Helper()
	dir := t.TempDir()
	activeFile := filepath.Join(dir, "active")
	fifo := filepath.Join(dir, "release")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	gate, err := os.OpenFile(fifo, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gate.Close() })
	activeJSON, err := json.Marshal(activeFile)
	if err != nil {
		t.Fatal(err)
	}
	fifoJSON, err := json.Marshal(fifo)
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "dexoar-fixture.mjs")
	if err := os.WriteFile(script, fmt.Appendf(nil, workspaceDexOARTemplate, activeJSON, fifoJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	rt.app.SetDexOARScript(script)
	handler := rt.Handler()
	request := func(method, path, body string, status int) []byte {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s: status %d, want %d, body %s", method, path, res.Code, status, res.Body.String())
		}
		return res.Body.Bytes()
	}
	request(http.MethodPut, "/api/settings/providers/native-fixture", `{"api":"oar","args":"demo","models":["default"]}`, http.StatusOK)
	var session struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(request(http.MethodPost, "/api/bots/default/sessions", "", http.StatusCreated), &session); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/bots/default/sessions/%d", session.ID)
	request(http.MethodPut, path+"/settings", `{"provider":"native-fixture","modelId":"default"}`, http.StatusOK)
	request(http.MethodPost, path+"/messages", fmt.Sprintf(`{"id":%q,"text":"Use the local workspace tools"}`, uuid.NewV7().String()), http.StatusAccepted)
	wait, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		data, err := os.ReadFile(activeFile)
		var servers []workspaceServer
		if err == nil && json.Unmarshal(data, &servers, json.MatchCaseInsensitiveNames(true)) == nil {
			return servers, func() {
				if _, err := gate.WriteString("release\n"); err != nil {
					t.Fatal(err)
				}
			}
		}
		select {
		case <-wait.Done():
			history := request(http.MethodGet, path+"/history?before=9223372036854775807", "", http.StatusOK)
			t.Fatalf("OAR CLI did not start the turn: %v, history %s", err, history)
		case <-tick.C:
		}
	}
}
