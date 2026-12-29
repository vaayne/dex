package cliproc_test

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/vaayne/dex/internal/cliproc"
)

func TestUserSelectsBridgeCredentials(t *testing.T) {
	// Given a legacy environment and a private grant for another endpoint.
	const legacy = cliproc.CLIMCPTokenPrefix + "legacy"
	const current = cliproc.CLIMCPTokenPrefix + "current"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if r.URL.Path == "/legacy" && auth == "Bearer "+legacy || r.URL.Path == "/current" && auth == "Bearer "+current {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	t.Setenv("DEX_MCP_URL", server.URL+"/legacy")
	t.Setenv("DEX_MCP_TOKEN", legacy)
	path := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(path, []byte(current), 0600); err != nil {
		t.Fatal(err)
	}
	endpoint := server.URL + "/current"
	args := []string{"--url", endpoint, "--token-file", path}
	run := func(args []string) error {
		return cliproc.RunCLIMCPCommand(t.Context(), strings.NewReader("{}\n"), io.Discard, args)
	}
	// When arguments are present, only the file grant can use the current endpoint.
	if err := run(nil); err != nil {
		t.Fatal("legacy environment failed")
	}
	t.Setenv("DEX_MCP_TOKEN", cliproc.CLIMCPTokenPrefix+"stale")
	if err := run(args); err != nil {
		t.Error("stale environment affected explicit launch")
	}
	// Then invalid inputs fail even when the legacy endpoint is usable.
	t.Setenv("DEX_MCP_TOKEN", legacy)
	reject := func(args []string) {
		t.Helper()
		err := run(args)
		if err == nil || err.Error() != "invalid Dex MCP bridge configuration" {
			t.Fatal("expected a fixed configuration error")
		}
	}
	reject(args[:3])
	reject([]string{"--url", endpoint, "--url", endpoint})
	reject([]string{"--url", endpoint, "--token-file", path + ".missing"})
	reject([]string{"--url", endpoint + "?value=" + current, "--token-file", path})
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 4097)), 0600); err != nil {
		t.Fatal(err)
	}
	reject(args)
}

func TestUserDiagnosesFileBridgeFailures(t *testing.T) {
	// Given a private turn grant and a server that rejects it.
	t.Setenv("DEX_MCP_URL", "")
	t.Setenv("DEX_MCP_TOKEN", "")
	token := cliproc.CLIMCPTokenPrefix + strings.Repeat("A", 43)
	path := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(path, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "private response", http.StatusUnauthorized)
	}))
	defer server.Close()
	run := func() error {
		args := []string{"--url", server.URL + "/private-path", "--token-file", path}
		err := cliproc.RunCLIMCPCommand(t.Context(), strings.NewReader("{}\n"), io.Discard, args)
		if err == nil || strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "private") {
			t.Fatal("missing or unsafe diagnostic")
		}
		return err
	}
	// When the server refuses authorization, the status is visible.
	if !strings.Contains(run().Error(), "HTTP 401") {
		t.Error("missing HTTP status")
	}
	// Then a closed listener produces a distinct transport error.
	server.Close()
	if _, ok := errors.AsType[*net.OpError](run()); !ok {
		t.Error("missing connection error")
	}
}

func TestCLIMCPBridgeFallsBackFromDiscoverProbeAndListsTools(t *testing.T) {
	t.Parallel()
	server := mcp.NewServer(&mcp.Implementation{Name: "dex", Version: "1"}, &mcp.ServerOptions{
		SupportedProtocolVersions: []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"},
	})
	server.AddTool(&mcp.Tool{
		Name:        "memory_read",
		Description: "Read Bot memory.",
		InputSchema: map[string]any{"type": "object"},
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, DisableLocalhostProtection: true,
	})
	ts := httptest.NewServer(handler)
	defer ts.Close()

	// Codex and Antigravity send a pre-initialize server/discover probe with a 2026 protocolVersion in _meta.
	// The bridge must repeat that version in the HTTP header so the server answers with UnsupportedProtocolVersion,
	// the error that makes clients fall back to initialize, and not with a header error that ends the handshake.
	const calls = `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"probe","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}}}}
{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"antigravity-client","version":"1.0"}}}
{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}
{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{}}
`
	output := runBridgeLikeClient(t, ts.URL, calls)
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSON-RPC replies (discover error, initialize, tools/list), got %d:\n%s", len(lines), output)
	}
	var discover struct {
		ID    int `json:"id"`
		Error struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &discover); err != nil || discover.ID != 1 || discover.Error.Code != mcp.CodeUnsupportedProtocolVersion {
		t.Fatalf("expected UnsupportedProtocolVersion for server/discover, got %s (%v)", lines[0], err)
	}
	var listed struct {
		ID     int `json:"id"`
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &listed); err != nil || listed.ID != 3 {
		t.Fatalf("expected tools/list response, got %s (%v)", lines[2], err)
	}
	if len(listed.Result.Tools) != 1 || listed.Result.Tools[0].Name != "memory_read" {
		t.Fatalf("expected memory_read in tools/list, got %+v", listed.Result.Tools)
	}
}

func TestCLIMCPBridgeServesModernClient(t *testing.T) {
	t.Parallel()
	server := mcp.NewServer(&mcp.Implementation{Name: "dex", Version: "1"}, &mcp.ServerOptions{
		SupportedProtocolVersions: []string{"2026-07-28", "2025-11-25"},
	})
	server.AddTool(&mcp.Tool{
		Name:        "memory_read",
		Description: "Read Bot memory.",
		InputSchema: map[string]any{"type": "object"},
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
	})
	// This URI looks like an encoded header value. Sent as is, the SDK would decode it to "not" and reject
	// the request, so it proves that the bridge Base64-encodes Mcp-Name when the spec requires it.
	const uri = "=?base64?bm90?="
	server.AddResource(&mcp.Resource{URI: uri, Name: "log"}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, Text: "ok"}}}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, DisableLocalhostProtection: true,
	})
	ts := httptest.NewServer(handler)
	defer ts.Close()

	const meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"probe","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}}`
	calls := `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{` + meta + `}}
{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{` + meta + `}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"memory_read","arguments":{},` + meta + `}}
{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"` + uri + `",` + meta + `}}
`
	output := runBridgeLikeClient(t, ts.URL, calls)
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 JSON-RPC replies, got %d:\n%s", len(lines), output)
	}
	for i, line := range lines {
		var reply struct {
			ID     int            `json:"id"`
			Result map[string]any `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &reply); err != nil || reply.ID != i+1 || reply.Result == nil {
			t.Fatalf("expected a result for request %d, got %s (%v)", i+1, line, err)
		}
	}
}

func TestCLIMCPBridgeRejectsNonJSONRPCBadRequest(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "bad gateway input", http.StatusBadRequest)
	}))
	defer ts.Close()

	var output strings.Builder
	err := cliproc.RunCLIMCPBridge(t.Context(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`+"\n"), &output, ts.URL, cliproc.CLIMCPTokenPrefix+"test")
	if err == nil || !strings.Contains(err.Error(), "HTTP 400") {
		t.Fatalf("expected HTTP 400 failure for non-JSON-RPC body, got %v", err)
	}
	if output.Len() != 0 {
		t.Fatalf("expected no forwarded stdout on non-JSON-RPC 400, got %q", output.String())
	}
}

func TestCLIMCPBridgeSlowCallDoesNotBlockLaterRequest(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	slowSeen := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			ID int `json:"id"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &msg)
		if msg.ID == 1 {
			close(slowSeen)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-11-25"}}`, msg.ID)
	}))
	defer ts.Close()
	// Release the held request before ts.Close waits for it, also when the test fails early.
	releaseSlow := sync.OnceFunc(func() { close(release) })
	defer releaseSlow()

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := cliproc.RunCLIMCPBridge(t.Context(), inR, outW, ts.URL, cliproc.CLIMCPTokenPrefix+"test")
		_ = outW.Close()
		done <- err
	}()
	lines := make(chan string, 2)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(outR)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	next := func() string {
		select {
		case line := <-lines:
			return line
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for a bridge reply")
			return ""
		}
	}

	_, _ = io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow"}}`+"\n")
	select {
	case <-slowSeen:
	case <-time.After(10 * time.Second):
		t.Fatal("the slow request did not reach the server")
	}
	// A sequential bridge does not read stdin while the slow request runs, so do not block on this write.
	go func() { _, _ = io.WriteString(inW, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`+"\n") }()
	if line := next(); !strings.Contains(line, `"id":2`) {
		t.Fatalf("expected the fast reply first, got %s", line)
	}
	releaseSlow()
	if line := next(); !strings.Contains(line, `"id":1`) {
		t.Fatalf("expected the slow reply after release, got %s", line)
	}
	_ = inW.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the bridge did not stop at EOF")
	}
}

// runBridgeLikeClient sends one request at a time and waits for its reply, as an MCP client
// does during the handshake. The bridge answers concurrent requests in completion order.
func runBridgeLikeClient(t *testing.T, url, calls string) string {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := cliproc.RunCLIMCPBridge(t.Context(), inR, outW, url, cliproc.CLIMCPTokenPrefix+"test")
		_ = outW.Close()
		done <- err
	}()
	replies := bufio.NewReader(outR)
	var output strings.Builder
	for line := range strings.SplitSeq(strings.TrimSpace(calls), "\n") {
		_, _ = io.WriteString(inW, line+"\n")
		if strings.Contains(line, `"id"`) {
			reply, err := replies.ReadString('\n')
			if err != nil {
				t.Fatalf("read reply: %v", err)
			}
			output.WriteString(reply)
		}
	}
	_ = inW.Close()
	if err := <-done; err != nil {
		t.Fatalf("bridge failed: %v", err)
	}
	return output.String()
}

func TestUserRecoversBridgeAfterPostInitFailuresWithoutReplay(t *testing.T) {
	t.Parallel()
	// Given an MCP server behind a controllable proxy that can fail with empty 200, 401, or disconnect.
	const secretToken = cliproc.CLIMCPTokenPrefix + "super-secret-token-value-1234567890"
	const secretBody = "secret-upstream-body-leak-check"
	server := mcp.NewServer(&mcp.Implementation{Name: "dex", Version: "1"}, &mcp.ServerOptions{
		SupportedProtocolVersions: []string{"2025-11-25"},
	})
	var sideEffectCalls int
	var callsMu sync.Mutex
	server.AddTool(&mcp.Tool{
		Name:        "read_note",
		Description: "Read a note.",
		InputSchema: map[string]any{"type": "object"},
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "note-ok"}}}, nil
	})
	server.AddTool(&mcp.Tool{
		Name:        "mutate_note",
		Description: "Side-effecting tool.",
		InputSchema: map[string]any{"type": "object"},
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		callsMu.Lock()
		sideEffectCalls++
		callsMu.Unlock()
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "mutated"}}}, nil
	})
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, DisableLocalhostProtection: true,
	})

	var modeMu sync.Mutex
	mode := "ok"
	var toolCallAttempts int
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modeMu.Lock()
		m := mode
		if r.Header.Get("Mcp-Method") == "tools/call" {
			toolCallAttempts++
		}
		modeMu.Unlock()
		switch m {
		case "empty200":
			w.WriteHeader(http.StatusOK)
		case "401":
			http.Error(w, secretBody, http.StatusUnauthorized)
		case "hijack_close":
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
			w.WriteHeader(http.StatusBadGateway)
		default:
			mcpHandler.ServeHTTP(w, r)
		}
	}))
	defer proxy.Close()

	// When initialize receives an empty HTTP 200 (incident #473), the bridge fails with a safe, specific error.
	modeMu.Lock()
	mode = "empty200"
	modeMu.Unlock()
	var initOut, initLog strings.Builder
	initErr := cliproc.RunCLIMCPBridgeWithStderr(t.Context(),
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`+"\n"),
		&initOut, &initLog, proxy.URL+"/secret-path", secretToken)
	if initErr == nil {
		t.Fatal("expected initialization failure on empty HTTP 200")
	}
	if !strings.Contains(initErr.Error(), "initialization") || !strings.Contains(initErr.Error(), "empty HTTP 200") {
		t.Fatalf("expected initialization + empty HTTP 200 diagnostic, got: %v", initErr)
	}
	if strings.Contains(initErr.Error(), secretToken) || strings.Contains(initErr.Error(), "secret-path") || strings.Contains(initErr.Error(), secretBody) {
		t.Fatalf("bridge error leaked sensitive data: %v", initErr)
	}
	if !strings.Contains(initLog.String(), "phase=initialization") || !strings.Contains(initLog.String(), "kind=empty_response") || !strings.Contains(initLog.String(), "status=200") {
		t.Fatalf("expected structured init empty-200 log, got: %q", initLog.String())
	}
	if strings.Contains(initLog.String(), secretToken) || strings.Contains(initLog.String(), "secret-path") || strings.Contains(initLog.String(), secretBody) {
		t.Fatalf("bridge init log leaked sensitive data: %q", initLog.String())
	}
	if initOut.Len() != 0 {
		t.Fatalf("expected no stdout on failed initialize, got %q", initOut.String())
	}

	// When the bridge initializes cleanly and then encounters empty 200, 401, and disconnect on subsequent requests,
	// it returns JSON-RPC errors without replaying calls, and recovers on the same bridge once the proxy is healthy.
	modeMu.Lock()
	mode = "ok"
	toolCallAttempts = 0
	modeMu.Unlock()

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var bridgeLog strings.Builder
	done := make(chan error, 1)
	go func() {
		err := cliproc.RunCLIMCPBridgeWithStderr(t.Context(), inR, outW, &bridgeLog, proxy.URL+"/secret-path", secretToken)
		_ = outW.Close()
		done <- err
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

	initReply := sendAndRead(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	if !strings.Contains(initReply, `"protocolVersion":"2025-11-25"`) {
		t.Fatalf("unexpected initialize reply: %s", initReply)
	}
	_, _ = io.WriteString(inW, `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`+"\n")

	for i, tc := range []struct {
		mode     string
		wantText string
	}{
		{"empty200", "empty HTTP 200"},
		{"401", "HTTP 401"},
		{"hijack_close", "transport"},
	} {
		modeMu.Lock()
		mode = tc.mode
		before := toolCallAttempts
		modeMu.Unlock()
		reqID := i + 2
		reply := sendAndRead(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"mutate_note","arguments":{}}}`, reqID))
		if !strings.Contains(reply, `"error"`) || !strings.Contains(reply, tc.wantText) {
			t.Fatalf("mode %s: expected JSON-RPC error containing %q, got %s", tc.mode, tc.wantText, reply)
		}
		if strings.Contains(reply, secretToken) || strings.Contains(reply, "secret-path") || strings.Contains(reply, secretBody) {
			t.Fatalf("mode %s: JSON-RPC error leaked sensitive data: %s", tc.mode, reply)
		}
		modeMu.Lock()
		delta := toolCallAttempts - before
		modeMu.Unlock()
		if delta != 1 {
			t.Fatalf("mode %s: expected exactly 1 attempt (no replay), got %d", tc.mode, delta)
		}
	}
	callsMu.Lock()
	if sideEffectCalls != 0 {
		t.Fatalf("failed calls must not have executed side effects, got %d", sideEffectCalls)
	}
	callsMu.Unlock()

	// Then once the proxy recovers, the same bridge lists tools and runs a read-only call cleanly.
	modeMu.Lock()
	mode = "ok"
	modeMu.Unlock()
	listReply := sendAndRead(`{"jsonrpc":"2.0","id":10,"method":"tools/list","params":{}}`)
	if !strings.Contains(listReply, `"read_note"`) {
		t.Fatalf("expected read_note after recovery, got %s", listReply)
	}
	callReply := sendAndRead(`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"read_note","arguments":{}}}`)
	if !strings.Contains(callReply, `"note-ok"`) {
		t.Fatalf("expected note-ok after recovery, got %s", callReply)
	}

	_ = inW.Close()
	if err := <-done; err != nil {
		t.Fatalf("bridge exited with error after recovery: %v", err)
	}
	logs := bridgeLog.String()
	for _, want := range []string{"phase=request kind=empty_response status=200", "phase=request kind=http_status status=401", "phase=request kind=transport_error status=0"} {
		if !strings.Contains(logs, want) {
			t.Fatalf("bridge stderr logs missing %q:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, secretToken) || strings.Contains(logs, "secret-path") || strings.Contains(logs, secretBody) {
		t.Fatalf("bridge stderr logs leaked sensitive data:\n%s", logs)
	}
}

func TestUserBridgeDoesNotLeakUntrustedMethodOrHTTPResponseInLogsOrErrors(t *testing.T) {
	t.Parallel()
	const token = cliproc.CLIMCPTokenPrefix + "sentinel-token-value-1234567890"

	// Case 1: Untrusted JSON-RPC method sent to unreachable 127.0.0.1:1 must never echo in stderr or error.
	const methodSentinel = "SENTINEL_BODY_287"
	var out1, log1 strings.Builder
	err1 := cliproc.RunCLIMCPBridgeWithStderr(t.Context(),
		strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":{}}`+"\n", methodSentinel)),
		&out1, &log1, "http://127.0.0.1:1/secret-route", token)
	if err1 == nil {
		t.Fatal("expected transport error for 127.0.0.1:1")
	}
	if strings.Contains(err1.Error(), methodSentinel) || strings.Contains(log1.String(), methodSentinel) {
		t.Fatalf("untrusted method leaked: err=%q log=%q", err1.Error(), log1.String())
	}
	if strings.Contains(err1.Error(), "secret-route") || strings.Contains(log1.String(), "secret-route") ||
		strings.Contains(err1.Error(), token) || strings.Contains(log1.String(), token) {
		t.Fatalf("token or URL leaked: err=%q log=%q", err1.Error(), log1.String())
	}
	if !strings.Contains(log1.String(), "kind=transport_error") || !strings.Contains(log1.String(), "method=other") {
		t.Fatalf("expected safe fixed method classification in stderr log, got: %q", log1.String())
	}

	// Case 2: Raw malformed HTTP response line must never echo in stderr or returned error.
	const httpLineSentinel = "SENTINEL_HTTP_LINE_287"
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, httpLineSentinel+"\r\n\r\n")
	}()
	var out2, log2 strings.Builder
	err2 := cliproc.RunCLIMCPBridgeWithStderr(t.Context(),
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`+"\n"),
		&out2, &log2, "http://"+ln.Addr().String()+"/secret-route", token)
	if err2 == nil {
		t.Fatal("expected transport error for malformed HTTP response")
	}
	if strings.Contains(err2.Error(), httpLineSentinel) || strings.Contains(log2.String(), httpLineSentinel) {
		t.Fatalf("malformed HTTP line leaked: err=%q log=%q", err2.Error(), log2.String())
	}
	if !strings.Contains(log2.String(), "phase=initialization") || !strings.Contains(log2.String(), "kind=transport_error") {
		t.Fatalf("expected safe transport diagnostic, got: %q", log2.String())
	}
}

func TestUserBridgeSendsAckOnlyAfterValidToolsListResult(t *testing.T) {
	t.Parallel()
	const token = cliproc.CLIMCPTokenPrefix + "ack-test-token"
	var (
		mu       sync.Mutex
		mode     = "empty200"
		ackCount int
	)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get(cliproc.CLIMCPBridgeAckHeader) == "tools/list" {
			mu.Lock()
			ackCount++
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		method := r.Header.Get("Mcp-Method")
		if method == "initialize" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25","capabilities":{},"serverInfo":{"name":"dex","version":"1"}}}`)
			return
		}
		mu.Lock()
		m := mode
		mu.Unlock()
		switch m {
		case "empty200":
			w.WriteHeader(http.StatusOK)
		case "401":
			w.WriteHeader(http.StatusUnauthorized)
		case "rpc_error":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"boom"}}`)
		case "ok":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":3,"result":{"tools":[{"name":"ping","inputSchema":{"type":"object"}}]}}`)
		}
	}))
	defer ts.Close()

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		defer outW.Close()
		done <- cliproc.RunCLIMCPBridge(t.Context(), inR, outW, ts.URL, token)
	}()
	lines := bufio.NewScanner(outR)
	sendAndRead := func(req string) string {
		t.Helper()
		if _, err := io.WriteString(inW, req+"\n"); err != nil {
			t.Fatal(err)
		}
		if !lines.Scan() {
			t.Fatalf("bridge closed early: %v", lines.Err())
		}
		return lines.Text()
	}

	_ = sendAndRead(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	for _, failMode := range []string{"empty200", "401", "rpc_error"} {
		mu.Lock()
		mode = failMode
		mu.Unlock()
		_ = sendAndRead(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	}
	mu.Lock()
	acksBeforeOK := ackCount
	mode = "ok"
	mu.Unlock()
	if acksBeforeOK != 0 {
		t.Fatalf("bridge sent tools/list ack on failed responses: acks=%d", acksBeforeOK)
	}

	reply := sendAndRead(`{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{}}`)
	if !strings.Contains(reply, `"ping"`) {
		t.Fatalf("unexpected tools/list reply: %s", reply)
	}
	_ = inW.Close()
	if err := <-done; err != nil {
		t.Fatalf("bridge exited with error: %v", err)
	}
	mu.Lock()
	acksAfterOK := ackCount
	mu.Unlock()
	if acksAfterOK != 1 {
		t.Fatalf("bridge did not send exactly 1 ack after valid tools/list result: acks=%d", acksAfterOK)
	}
}

type orderCheckWriter struct {
	mu           sync.Mutex
	w            io.Writer
	failNext     bool
	failErr      error
	writes       int
	onWriteAfter func(n int)
}

func (o *orderCheckWriter) Write(p []byte) (int, error) {
	o.mu.Lock()
	if o.failNext {
		err := o.failErr
		o.mu.Unlock()
		return 0, err
	}
	o.writes++
	n := o.writes
	cb := o.onWriteAfter
	o.mu.Unlock()
	written, err := o.w.Write(p)
	if err == nil && cb != nil {
		cb(n)
	}
	return written, err
}

func TestUserBridgeValidatesToolsListAndWritesStdoutBeforeAck(t *testing.T) {
	t.Parallel()
	const token = cliproc.CLIMCPTokenPrefix + "strict-ack-token"
	const sentinelBody = "SENTINEL_TOOLS_LIST_ERR_287"

	var (
		mu             sync.Mutex
		mode           string
		ackCount       int
		stdoutFinished bool
		ackBeforeWrite bool
	)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get(cliproc.CLIMCPBridgeAckHeader) == "tools/list" {
			mu.Lock()
			ackCount++
			if !stdoutFinished {
				ackBeforeWrite = true
			}
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		method := r.Header.Get("Mcp-Method")
		if method == "initialize" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25","capabilities":{},"serverInfo":{"name":"dex","version":"1"}}}`)
			return
		}
		mu.Lock()
		m := mode
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch m {
		case "wrong_id":
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":999,"result":{"tools":[{"name":"ping","inputSchema":{"type":"object"}}]}}`)
		case "precision_id_mismatch":
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":9007199254740993,"result":{"tools":[{"name":"ping","inputSchema":{"type":"object"}}]}}`)
		case "type_id_mismatch":
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"ping","inputSchema":{"type":"object"}}]}}`)
		case "empty_result":
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":3,"result":{}}`)
		case "bad_tools_type":
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":4,"result":{"tools":"not-an-array"}}`)
		case "empty_tools":
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":5,"result":{"tools":[]}}`)
		case "unnamed_tool":
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":6,"result":{"tools":[{"name":"ping","inputSchema":{"type":"object"}},{"name":"   ","inputSchema":{"type":"object"}}]}}`)
		case "missing_schema":
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":7,"result":{"tools":[{"name":"ping"}]}}`)
		case "bad_schema_type":
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":8,"result":{"tools":[{"name":"ping","inputSchema":"object"}]}}`)
		case "result_and_error":
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":9,"result":{"tools":[{"name":"ping","inputSchema":{"type":"object"}}]},"error":{"code":-32000,"message":"`+sentinelBody+`"}}`)
		case "ok_int":
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":9007199254740993,"result":{"tools":[{"name":"ping","inputSchema":{"type":"object"}}]}}`)
		case "ok_str":
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":"req-\u006fk","result":{"tools":[{"name":"ping","inputSchema":{"type":"object"}}]}}`)
		}
	}))
	defer ts.Close()

	// Part 1: invalid tools/list payloads never ACK, never hang, and never leak untrusted bodies;
	// valid tools/list ACKs only AFTER the full line is written to stdout.
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var errLog strings.Builder
	invalidCases := []struct {
		mode      string
		id        string
		wantError bool
	}{
		{"wrong_id", "2", true},
		{"precision_id_mismatch", "9007199254740992", true},
		{"type_id_mismatch", `"2"`, true},
		{"empty_result", "3", false},
		{"bad_tools_type", "4", false},
		{"empty_tools", "5", false},
		{"unnamed_tool", "6", false},
		{"missing_schema", "7", false},
		{"bad_schema_type", "8", false},
		{"result_and_error", "9", true},
	}
	firstValidWrite := 1 + len(invalidCases) + 1
	trackedOut := &orderCheckWriter{
		w: outW,
		onWriteAfter: func(n int) {
			if n >= firstValidWrite {
				mu.Lock()
				stdoutFinished = true
				mu.Unlock()
			}
		},
	}
	done := make(chan error, 1)
	go func() {
		defer outW.Close()
		done <- cliproc.RunCLIMCPBridgeWithStderr(t.Context(), inR, trackedOut, &errLog, ts.URL, token)
	}()
	replies := bufio.NewReader(outR)
	sendAndRead := func(req string) string {
		t.Helper()
		if _, err := io.WriteString(inW, req+"\n"); err != nil {
			t.Fatal(err)
		}
		line, err := replies.ReadString('\n')
		if err != nil {
			t.Fatalf("read reply for %s: %v", req, err)
		}
		return strings.TrimSpace(line)
	}

	_ = sendAndRead(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)

	for _, tc := range invalidCases {
		mu.Lock()
		mode = tc.mode
		mu.Unlock()
		reply := sendAndRead(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":"tools/list","params":{}}`, tc.id))
		if !strings.Contains(reply, fmt.Sprintf(`"id":%s`, tc.id)) {
			t.Fatalf("case %s: reply id mismatch (would hang CLI): %s", tc.mode, reply)
		}
		if tc.wantError && !strings.Contains(reply, `"error"`) {
			t.Fatalf("case %s: expected JSON-RPC error reply, got %s", tc.mode, reply)
		}
		if strings.Contains(reply, sentinelBody) {
			t.Fatalf("case %s: reply leaked sentinel: %s", tc.mode, reply)
		}
	}

	mu.Lock()
	acksAfterInvalid := ackCount
	mode = "ok_int"
	mu.Unlock()
	if acksAfterInvalid != 0 {
		t.Fatalf("bridge ACKed invalid tools/list responses: acks=%d", acksAfterInvalid)
	}

	okIntReply := sendAndRead(`{"jsonrpc":"2.0","id":9007199254740993,"method":"tools/list","params":{}}`)
	if !strings.Contains(okIntReply, `"id":9007199254740993`) || !strings.Contains(okIntReply, `"ping"`) {
		t.Fatalf("unexpected valid large-int tools/list reply: %s", okIntReply)
	}
	mu.Lock()
	mode = "ok_str"
	mu.Unlock()
	okStrReply := sendAndRead(`{"jsonrpc":"2.0","id":"req-ok","method":"tools/list","params":{}}`)
	if !strings.Contains(okStrReply, `"ping"`) {
		t.Fatalf("unexpected valid string-id tools/list reply: %s", okStrReply)
	}
	_ = inW.Close()
	if err := <-done; err != nil {
		t.Fatalf("bridge exited with error: %v", err)
	}
	mu.Lock()
	gotAcks := ackCount
	gotAckBeforeWrite := ackBeforeWrite
	mu.Unlock()
	if gotAcks != 2 {
		t.Fatalf("expected exactly 2 ACKs after valid tools/list controls, got %d", gotAcks)
	}
	if gotAckBeforeWrite {
		t.Fatal("bridge sent ACK before stdout write completed")
	}
	if strings.Contains(errLog.String(), sentinelBody) {
		t.Fatalf("stderr leaked sentinel body: %q", errLog.String())
	}

	// Part 2: stdout write failure on a valid tools/list response must NOT send ACK.
	mu.Lock()
	ackCount = 0
	mode = "ok_int"
	mu.Unlock()

	inR2, inW2 := io.Pipe()
	outR2, outW2 := io.Pipe()
	failOut := &orderCheckWriter{
		w:       outW2,
		failErr: errors.New("broken stdout pipe"),
	}
	done2 := make(chan error, 1)
	go func() {
		defer outW2.Close()
		done2 <- cliproc.RunCLIMCPBridge(t.Context(), inR2, failOut, ts.URL, token)
	}()
	replies2 := bufio.NewReader(outR2)
	_, _ = io.WriteString(inW2, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`+"\n")
	if _, err := replies2.ReadString('\n'); err != nil {
		t.Fatalf("init reply failed: %v", err)
	}
	failOut.mu.Lock()
	failOut.failNext = true
	failOut.mu.Unlock()
	_, _ = io.WriteString(inW2, `{"jsonrpc":"2.0","id":9007199254740993,"method":"tools/list","params":{}}`+"\n")
	_ = inW2.Close()
	err := <-done2
	if err == nil || !strings.Contains(err.Error(), "broken stdout pipe") {
		t.Fatalf("expected stdout write error, got %v", err)
	}
	mu.Lock()
	acksOnWriteFail := ackCount
	mu.Unlock()
	if acksOnWriteFail != 0 {
		t.Fatalf("bridge sent ACK despite stdout write failure: acks=%d", acksOnWriteFail)
	}
}
