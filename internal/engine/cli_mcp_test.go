package engine

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/cliproc"
	"github.com/vaayne/dex/internal/vault"
)

func TestUserWorkspaceCancellationUnblocksAnActiveCLITool(t *testing.T) {
	t.Parallel()
	checkCLIToolCancellation(t, false)
}

func TestUserRevokesCLIGrantWhileCodemodeWaitsForATool(t *testing.T) {
	t.Parallel()
	checkCLIToolCancellation(t, true)
}

func checkCLIToolCancellation(t *testing.T, code bool) {
	t.Helper()
	// Keep the turn and the HTTP request alive when the workspace stops.
	workspace, stop := context.WithCancel(t.Context())
	defer stop()
	bridge, err := NewCLIMCP(workspace, "")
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
	catalog := newCLITools()
	catalog.Expose(registration, tool, true)
	if err := catalog.compile(); err != nil {
		t.Fatal(err)
	}
	grant, revoke := bridge.grant(t.Context(), map[string]cliMCPTool{tool.name: catalog.tools[registration]}, TaskContext{BotID: "default", SourceRequestID: "active-turn"}, vault.Snapshot{}, "dex", server.URL, t.TempDir(), "")
	defer revoke()
	token := grant.token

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
		done <- cliproc.RunCLIMCPBridge(clientCtx, strings.NewReader(calls), &output, server.URL, token)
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

func TestCLIGrantServesModernAndLegacyMCPClients(t *testing.T) {
	t.Parallel()
	bridge, err := NewCLIMCP(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(bridge)
	defer server.Close()
	tool := NewContextTextTool("ping", "Return pong.", ObjectSchema(nil, map[string]any{}), true,
		func(context.Context, TaskContext, struct{}) (string, error) { return "pong", nil })
	registration := tool.Native("default")
	catalog := newCLITools()
	catalog.Expose(registration, tool, true)
	if err := catalog.compile(); err != nil {
		t.Fatal(err)
	}
	grant, revoke := bridge.grant(t.Context(), map[string]cliMCPTool{tool.name: catalog.tools[registration]}, TaskContext{BotID: "default", SourceRequestID: "active-turn"}, vault.Snapshot{}, "dex", server.URL, t.TempDir(), "")
	defer revoke()
	token := grant.token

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
		if err := cliproc.RunCLIMCPBridge(t.Context(), strings.NewReader(calls), &output, server.URL, token); err != nil {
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

type flushAndBlockWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	afterFlush  func()
}

func (w *flushAndBlockWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
	}
}

func (w *flushAndBlockWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.wroteHeader = true
		if w.Header().Get("Content-Length") == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(p)))
		}
		// Force the client onto a fresh connection for the follow-up ACK (matching a proxy/HTTP2
		// frontend) so the ACK arrives concurrently while this ServeHTTP call is still blocked.
		w.Header().Set("Connection", "close")
		code := w.status
		if code == 0 {
			code = http.StatusOK
		}
		w.ResponseWriter.WriteHeader(code)
	}
	n, err := w.ResponseWriter.Write(p)
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
	if w.afterFlush != nil {
		w.afterFlush()
		w.afterFlush = nil
	}
	return n, err
}

func TestCLIGrantReadinessHandlesEarlyAckAndIsolatesGrants(t *testing.T) {
	t.Parallel()
	cliMCP, err := NewCLIMCP(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	tool := NewContextTextTool("ping", "Return pong.", ObjectSchema(nil, map[string]any{}), true,
		func(context.Context, TaskContext, struct{}) (string, error) { return "pong", nil })
	registration := tool.Native("default")
	catalog := newCLITools()
	catalog.Expose(registration, tool, true)
	if err := catalog.compile(); err != nil {
		t.Fatal(err)
	}
	toolsMap := map[string]cliMCPTool{tool.name: catalog.tools[registration]}

	// Case 1: Real bridge sends ACK after reading the flushed tools/list response,
	// while the server's tools/list ServeHTTP has NOT yet returned.
	ackDone := make(chan struct{})
	listEntered := make(chan struct{})
	listReturned := make(chan struct{})
	ackBeforeReturn := make(chan bool, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(cliproc.CLIMCPBridgeAckHeader) == "tools/list" {
			select {
			case <-listReturned:
				ackBeforeReturn <- false
			default:
				ackBeforeReturn <- true
			}
			cliMCP.ServeHTTP(w, r)
			select {
			case <-ackDone:
			default:
				close(ackDone)
			}
			return
		}
		if r.Header.Get("Mcp-Method") == "tools/list" {
			select {
			case <-listEntered:
			default:
				close(listEntered)
			}
			bw := &flushAndBlockWriter{
				ResponseWriter: w,
				afterFlush: func() {
					select {
					case <-ackDone:
					case <-t.Context().Done():
					case <-time.After(3 * time.Second):
					}
				},
			}
			cliMCP.ServeHTTP(bw, r)
			close(listReturned)
			return
		}
		cliMCP.ServeHTTP(w, r)
	}))
	defer server.Close()

	grantA, revokeA := cliMCP.grant(t.Context(), toolsMap, TaskContext{BotID: "default", SourceRequestID: "early-ack-a"}, vault.Snapshot{}, "dex", server.URL, t.TempDir(), "")
	defer revokeA()
	grantB, revokeB := cliMCP.grant(t.Context(), toolsMap, TaskContext{BotID: "default", SourceRequestID: "early-ack-b"}, vault.Snapshot{}, "dex", server.URL, t.TempDir(), "")
	defer revokeB()

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	bridgeDone := make(chan error, 1)
	go func() {
		defer outW.Close()
		bridgeDone <- cliproc.RunCLIMCPBridge(t.Context(), inR, outW, server.URL, grantA.token)
	}()
	replies := bufio.NewReader(outR)
	sendAndRead := func(req string) string {
		t.Helper()
		if _, err := io.WriteString(inW, req+"\n"); err != nil {
			t.Fatalf("write request: %v", err)
		}
		line, err := replies.ReadString('\n')
		if err != nil {
			t.Fatalf("read reply for %s: %v", req, err)
		}
		return strings.TrimSpace(line)
	}

	initReply := sendAndRead(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}`)
	if !strings.Contains(initReply, `"protocolVersion":"2025-11-25"`) {
		t.Fatalf("unexpected initialize reply: %s", initReply)
	}
	_, _ = io.WriteString(inW, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n")
	listReply := sendAndRead(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	if !strings.Contains(listReply, `"tools"`) {
		t.Fatalf("unexpected tools/list reply: %s", listReply)
	}
	_ = inW.Close()
	if err := <-bridgeDone; err != nil {
		t.Fatalf("bridge failed: %v", err)
	}
	select {
	case <-listEntered:
	default:
		t.Fatal("tools/list was not intercepted")
	}
	select {
	case <-ackDone:
	default:
		t.Fatalf("bridge did not send ACK before tools/list ServeHTTP returned (listReply=%s)", listReply)
	}
	select {
	case <-listReturned:
	case <-time.After(3 * time.Second):
		t.Fatal("tools/list ServeHTTP did not return after ACK")
	}
	if !<-ackBeforeReturn {
		t.Fatal("test setup bug: ACK arrived after tools/list ServeHTTP returned")
	}
	if !grantA.used() {
		t.Fatal("grantA should be ready when ACK arrives before tools/list ServeHTTP returns")
	}
	if grantB.used() {
		t.Fatal("grantB must remain isolated from grantA readiness")
	}

	// Case 2: ACK alone (without server-side tools/list success) must NOT mark grant ready.
	plainServer := httptest.NewServer(cliMCP)
	defer plainServer.Close()

	ackOnlyGrant, revokeAckOnly := cliMCP.grant(t.Context(), toolsMap, TaskContext{BotID: "default", SourceRequestID: "ack-only"}, vault.Snapshot{}, "dex", plainServer.URL, t.TempDir(), "")
	defer revokeAckOnly()
	post := func(token, body string, headers map[string]string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, plainServer.URL, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if status := post(ackOnlyGrant.token, `{}`, map[string]string{cliproc.CLIMCPBridgeAckHeader: "tools/list"}); status != http.StatusNoContent {
		t.Fatalf("ack-only status = %d, want 204", status)
	}
	if ackOnlyGrant.used() {
		t.Fatal("ACK alone must not mark grant ready")
	}

	// Case 3: tools/list alone (without ACK) must NOT mark grant ready,
	// and another grant's ACK must NOT cross-contaminate it.
	listOnlyGrant, revokeListOnly := cliMCP.grant(t.Context(), toolsMap, TaskContext{BotID: "default", SourceRequestID: "list-only"}, vault.Snapshot{}, "dex", plainServer.URL, t.TempDir(), "")
	defer revokeListOnly()
	if status := post(listOnlyGrant.token, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}`, map[string]string{"Mcp-Method": "initialize"}); status != http.StatusOK {
		t.Fatalf("initialize status = %d, want 200", status)
	}
	if status := post(listOnlyGrant.token, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`, map[string]string{"Mcp-Method": "tools/list", "MCP-Protocol-Version": "2025-11-25"}); status != http.StatusOK {
		t.Fatalf("tools/list status = %d, want 200", status)
	}
	if status := post(ackOnlyGrant.token, `{}`, map[string]string{cliproc.CLIMCPBridgeAckHeader: "tools/list"}); status != http.StatusNoContent {
		t.Fatalf("other grant ack status = %d, want 204", status)
	}
	if listOnlyGrant.used() {
		t.Fatal("tools/list without its own ACK must not mark grant ready")
	}

	// Case 4: Successful tools/call marks grant ready even without tools/list or ACK.
	callOnlyGrant, revokeCallOnly := cliMCP.grant(t.Context(), toolsMap, TaskContext{BotID: "default", SourceRequestID: "call-only"}, vault.Snapshot{}, "dex", plainServer.URL, t.TempDir(), "")
	defer revokeCallOnly()
	if status := post(callOnlyGrant.token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"call_tool","arguments":{"name":"ping"}}}`, map[string]string{"Mcp-Method": "tools/call", "MCP-Protocol-Version": "2025-11-25"}); status != http.StatusOK {
		t.Fatalf("tools/call status = %d, want 200", status)
	}
	if !callOnlyGrant.used() {
		t.Fatal("successful tools/call should mark grant ready")
	}
}
