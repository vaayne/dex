package inapp

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"uuid"

	"github.com/recally-io/dex/internal/acpproc"
	"github.com/recally-io/dex/internal/engine"
)

func TestUserFindsLoginShellCLIsOnlyInDesktopLocalWorkspace(t *testing.T) {
	// The fixture shell adds a CLI that is absent from the app process PATH.
	dir := t.TempDir()
	cli := filepath.Join(dir, "codex-acp")
	shell := filepath.Join(dir, "shell")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nexport PATH=\"${SHELL%/*}\"\nexec /bin/sh -c \"$4\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", shell)

	for _, mobile := range []bool{false, true} {
		instance, err := Start(t.Context(), Config{DataDir: t.TempDir(), Mobile: mobile})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := instance.Close(); err != nil {
				t.Error(err)
			}
		})
		w := httptest.NewRecorder()
		instance.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/settings", nil))
		type localCLI struct {
			ID   string `json:"id"`
			Path string `json:"path"`
		}
		var settings struct {
			LocalCLIs []localCLI `json:"localClis"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &settings); err != nil || w.Code != http.StatusOK {
			t.Fatalf("mobile=%t: GET /api/settings: status %d, error %v", mobile, w.Code, err)
		}
		want := cli
		if mobile {
			want = ""
		}
		if !slices.ContainsFunc(settings.LocalCLIs, func(entry localCLI) bool {
			return entry.ID == "codex" && entry.Path == want
		}) {
			t.Errorf("mobile=%t: want Codex path %q in %+v", mobile, want, settings.LocalCLIs)
		}
	}
}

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
	if rt.mcpServer == nil || rt.mcpListener == nil {
		t.Fatal("Desktop did not start the MCP listener")
	}
	endpoint := "http://" + rt.mcpServer.Addr + engine.AcpMCPPath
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
	post(endpoint, acpproc.AcpMCPTokenPrefix+"invalid", http.StatusUnauthorized)
	servers, _ := holdWorkspaceAcpTurn(t, rt.Handler())
	if err := os.WriteFile(filepath.Join(dataDir, "memory", "native-note.txt"), []byte("loopback tool result"), 0o600); err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || servers[0].Type != "stdio" || !slices.Equal(servers[0].Args, []string{acpproc.AcpMCPBridge}) {
		t.Fatal("the CLI did not receive the Dex stdio bridge")
	}
	var url, token string
	for _, env := range servers[0].Env {
		switch env.Name {
		case "DEX_MCP_URL":
			url = env.Value
		case "DEX_MCP_TOKEN":
			token = env.Value
		}
	}
	if url != endpoint || !strings.HasPrefix(token, acpproc.AcpMCPTokenPrefix) {
		t.Fatalf("unexpected CLI bridge endpoint %q or missing token", url)
	}
	for _, path := range []string{"/", "/api/settings", "/api/acp%2Fmcp", "/api%2Facp/mcp", engine.AcpMCPPath + "/", engine.AcpMCPPath + "/extra"} {
		post("http://"+rt.mcpServer.Addr+path, token, http.StatusNotFound)
	}
	const calls = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"native-fixture","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"memory_read","arguments":{"path":"native-note.txt"}}}
`
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var output strings.Builder
	if err := acpproc.RunAcpMCPBridge(ctx, strings.NewReader(calls), &output, url, token); err != nil {
		t.Fatal(err)
	}
	_, reply, _ := strings.Cut(output.String(), "\n")
	var result struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(reply), &result); err != nil || result.Result.IsError || len(result.Result.Content) != 1 || result.Result.Content[0].Text != "loopback tool result" {
		t.Fatalf("ACP MCP read did not return the workspace note: %s (%v)", reply, err)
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
	if rt.mcpServer != nil || rt.mcpListener != nil {
		t.Fatal("Mobile started a TCP listener")
	}
	servers, release := holdWorkspaceAcpTurn(t, rt.Handler())
	if len(servers) != 0 {
		t.Fatal("Mobile advertised an ACP MCP server")
	}
	release()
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

// The real CLI subprocess records its setup and holds the turn on a FIFO.
const workspaceAcpCLI = `#!/bin/sh
set -eu
fixture=${0%/*}
while IFS= read -r line; do
  id=${line#*'"id":'}
  id=${id%%,*}
  case "$line" in
    *'"method":"initialize"'*) result='{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}' ;;
    *'"method":"session/new"'*) setup=$line; result='{"sessionId":"fixture"}' ;;
    *'"method":"session/load"'*|*'"method":"session/resume"'*) setup=$line; result='{}' ;;
    *'"method":"session/prompt"'*)
      printf '%s\n' "$setup" > "$fixture/active"
      read -r release < "$fixture/release"
      result='{"stopReason":"end_turn"}' ;;
    *) continue ;;
  esac
  printf '{"jsonrpc":"2.0","id":%s,"result":%s}\n' "$id" "$result"
done
`

func holdWorkspaceAcpTurn(t *testing.T, handler http.Handler) ([]engine.AcpMCPServer, func()) {
	t.Helper()
	dir := t.TempDir()
	program := filepath.Join(dir, "fixture-cli")
	if err := os.WriteFile(program, []byte(workspaceAcpCLI), 0o700); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "release")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	gate, err := os.OpenFile(fifo, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gate.Close() })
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
	request(http.MethodPut, "/api/settings/providers/native-fixture", fmt.Sprintf(`{"api":"acp","command":%q}`, program), http.StatusOK)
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
		data, err := os.ReadFile(filepath.Join(dir, "active"))
		var setup struct {
			Params struct {
				Servers []engine.AcpMCPServer `json:"mcpServers"`
			} `json:"params"`
		}
		if err == nil && json.Unmarshal(data, &setup) == nil {
			return setup.Params.Servers, func() {
				if _, err := gate.WriteString("release\n"); err != nil {
					t.Fatal(err)
				}
			}
		}
		select {
		case <-wait.Done():
			t.Fatalf("ACP CLI did not start the turn: %v", err)
		case <-tick.C:
		}
	}
}
