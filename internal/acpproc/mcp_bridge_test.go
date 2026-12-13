package acpproc_test

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/recally-io/dex/internal/acpproc"
)

func TestAcpMCPBridgeFallsBackFromDiscoverProbeAndListsTools(t *testing.T) {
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
	var output strings.Builder
	if err := acpproc.RunAcpMCPBridge(t.Context(), strings.NewReader(calls), &output, ts.URL, acpproc.AcpMCPTokenPrefix+"test"); err != nil {
		t.Fatalf("bridge failed after pre-initialize discover error: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSON-RPC replies (discover error, initialize, tools/list), got %d:\n%s", len(lines), output.String())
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

func TestAcpMCPBridgeRejectsNonJSONRPCBadRequest(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "bad gateway input", http.StatusBadRequest)
	}))
	defer ts.Close()

	var output strings.Builder
	err := acpproc.RunAcpMCPBridge(t.Context(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`+"\n"), &output, ts.URL, acpproc.AcpMCPTokenPrefix+"test")
	if err == nil || !strings.Contains(err.Error(), "HTTP 400") {
		t.Fatalf("expected HTTP 400 failure for non-JSON-RPC body, got %v", err)
	}
	if output.Len() != 0 {
		t.Fatalf("expected no forwarded stdout on non-JSON-RPC 400, got %q", output.String())
	}
}
