package engine

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/acpproc"
	"github.com/recally-io/dex/internal/vault"
)

func TestUserWorkspaceCancellationUnblocksAnActiveAcpTool(t *testing.T) {
	t.Parallel()
	checkAcpToolCancellation(t, false)
}

func TestUserRevokesAcpGrantWhileCodemodeWaitsForATool(t *testing.T) {
	t.Parallel()
	checkAcpToolCancellation(t, true)
}

func checkAcpToolCancellation(t *testing.T, code bool) {
	t.Helper()
	// Keep the turn and the HTTP request alive when the workspace stops.
	workspace, stop := context.WithCancel(t.Context())
	defer stop()
	bridge, err := NewAcpMCP(workspace, "", func(context.Context, GateCall) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	// The bridge sends each stdin line at once, so the test feeds initialize and the tool call
	// together. It must not shut down the server while initialize is still on the way.
	finished := make(chan struct{}, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bridge.ServeHTTP(w, r)
		finished <- struct{}{}
	}))
	defer server.Close()
	started := make(chan struct{})
	exited := make(chan struct{})
	tool := NewContextTextTool("wait_for_cancel", "Wait until Dex cancels the tool.", ObjectSchema(nil, map[string]any{}), true,
		func(ctx context.Context, _ TaskContext, _ struct{}) (string, error) {
			close(started)
			defer close(exited)
			<-ctx.Done()
			return "", ctx.Err()
		})
	registration := tool.Native("default")
	catalog := newAcpTools()
	catalog.Expose(registration, tool, true)
	if err := catalog.compile(); err != nil {
		t.Fatal(err)
	}
	grant, revoke := bridge.grant(t.Context(), map[string]acpMCPTool{tool.name: catalog.tools[registration]}, func() TaskContext {
		return TaskContext{BotID: "default", SourceRequestID: "active-turn"}
	}, vault.Snapshot{}, "dex", server.URL, t.TempDir())
	defer revoke()
	var token string
	for _, env := range grant[0].Env {
		if env.Name == "DEX_MCP_TOKEN" {
			token = env.Value
		}
	}

	calls := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"call_tool","arguments":{"name":"wait_for_cancel"}}}
`
	if code {
		calls = strings.Replace(calls, `"name":"call_tool","arguments":{"name":"wait_for_cancel"}`, `"name":"codemode","arguments":{"code":"return await tools.wait_for_cancel({});"}`, 1)
	}
	clientCtx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var output strings.Builder
	done := make(chan error, 1)
	go func() {
		done <- acpproc.RunAcpMCPBridge(clientCtx, strings.NewReader(calls), &output, server.URL, token)
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("bridge ended before the tool started: %v", err)
	case <-clientCtx.Done():
		t.Fatal("the tool did not start")
	}
	// Wait for initialize and notifications/initialized; the tool call is still running.
	for range 2 {
		select {
		case <-finished:
		case <-clientCtx.Done():
			t.Fatal("initialize did not finish")
		}
	}

	if code {
		revoke()
	} else {
		stop()
	}
	shutdown, cancelShutdown := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancelShutdown()
	if err := server.Config.Shutdown(shutdown); err != nil {
		t.Fatalf("the running tool blocked HTTP drain: %v", err)
	}
	select {
	case err := <-done:
		if err != nil || !strings.Contains(output.String(), `"isError":true`) {
			t.Fatalf("expected an MCP tool cancellation, got %s (%v)", output.String(), err)
		}
		select {
		case <-exited:
		default:
			t.Fatal("the tool was still running after the bridge returned")
		}
	case <-shutdown.Done():
		t.Fatal("the bridge did not receive the tool cancellation")
	}
}

func TestAcpGrantServesModernAndLegacyMCPClients(t *testing.T) {
	t.Parallel()
	bridge, err := NewAcpMCP(t.Context(), "", func(context.Context, GateCall) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(bridge)
	defer server.Close()
	tool := NewContextTextTool("ping", "Return pong.", ObjectSchema(nil, map[string]any{}), true,
		func(context.Context, TaskContext, struct{}) (string, error) { return "pong", nil })
	registration := tool.Native("default")
	catalog := newAcpTools()
	catalog.Expose(registration, tool, true)
	if err := catalog.compile(); err != nil {
		t.Fatal(err)
	}
	grant, revoke := bridge.grant(t.Context(), map[string]acpMCPTool{tool.name: catalog.tools[registration]}, func() TaskContext {
		return TaskContext{BotID: "default", SourceRequestID: "active-turn"}
	}, vault.Snapshot{}, "dex", server.URL, t.TempDir())
	defer revoke()
	token := grant[0].Env[slices.IndexFunc(grant[0].Env, func(env acpMCPEnvVar) bool { return env.Name == "DEX_MCP_TOKEN" })].Value

	const meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"fixture","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}}`
	for name, calls := range map[string]string{
		"modern": `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{` + meta + `}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"call_tool","arguments":{"name":"ping"},` + meta + `}}
`,
		"legacy": `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"call_tool","arguments":{"name":"ping"}}}
`,
	} {
		var output strings.Builder
		if err := acpproc.RunAcpMCPBridge(t.Context(), strings.NewReader(calls), &output, server.URL, token); err != nil {
			t.Fatalf("%s: bridge failed: %v", name, err)
		}
		lines := strings.Split(strings.TrimSpace(output.String()), "\n")
		// The bridge sends the lines at once, so the fast tool reply can come first.
		if len(lines) == 2 && strings.Contains(lines[0], `"id":2`) {
			lines[0], lines[1] = lines[1], lines[0]
		}
		var first struct {
			Result struct {
				SupportedVersions []string                  `json:"supportedVersions"`
				ProtocolVersion   string                    `json:"protocolVersion"`
				Capabilities      map[string]map[string]any `json:"capabilities"`
			} `json:"result"`
		}
		if len(lines) != 2 || json.Unmarshal([]byte(lines[0]), &first) != nil {
			t.Fatalf("%s: expected two JSON-RPC replies, got:\n%s", name, output.String())
		}
		if name == "modern" && !slices.Contains(first.Result.SupportedVersions, "2026-07-28") {
			t.Fatalf("modern: discover did not offer 2026-07-28: %s", lines[0])
		}
		if name == "legacy" && first.Result.ProtocolVersion != "2025-11-25" {
			t.Fatalf("legacy: initialize did not keep 2025-11-25: %s", lines[0])
		}
		if tools, ok := first.Result.Capabilities["tools"]; !ok || tools["listChanged"] != nil {
			t.Fatalf("%s: expected tools without listChanged, got %s", name, lines[0])
		}
		if !strings.Contains(lines[1], `"id":2`) || !strings.Contains(lines[1], "pong") || strings.Contains(lines[1], `"isError":true`) {
			t.Fatalf("%s: expected ping to return pong, got %s", name, lines[1])
		}
	}
}
