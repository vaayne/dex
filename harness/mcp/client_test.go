package mcp_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/vaayne/dex/harness/mcp"
)

func TestUserMCPListsAndCallsAuthorizedTool(t *testing.T) {
	t.Parallel()
	server := sdk.NewServer(&sdk.Implementation{Name: "local", Version: "1"}, nil)
	server.AddTool(&sdk.Tool{
		Name: "read_note", InputSchema: map[string]any{"type": "object"},
	}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "local note"}, &sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: "file:///note.png", MIMEType: "image/png", Blob: []byte{0, 255, 1}}}}}, nil
	})
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true,
	})
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer local-test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer httpServer.Close()
	ctx := t.Context()

	unauthorized, err := mcp.NewStreamableHTTPTransport(mcp.StreamableHTTPTransportOptions{URL: httpServer.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer unauthorized.Close()
	client := mcp.NewClient(mcp.ClientOptions{Name: "dex-test", Version: "1", RequestTimeoutMs: 10_000})
	defer client.Close()
	_, err = client.Connect(ctx, unauthorized)
	if status, ok := errors.AsType[*mcp.HTTPError](err); !ok || status.Status != http.StatusUnauthorized {
		t.Fatalf("unauthorized connection error = %v", err)
	}

	authorized, err := mcp.NewStreamableHTTPTransport(mcp.StreamableHTTPTransportOptions{
		URL: httpServer.URL, Headers: map[string]string{"Authorization": "Bearer local-test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Connect(ctx, authorized); err != nil {
		t.Fatal(err)
	}
	tools, err := client.ListTools(ctx, mcp.RequestOptions{})
	if err != nil || len(tools) != 1 || tools[0].Name != "read_note" {
		t.Fatalf("tools = %+v, %v", tools, err)
	}
	result, err := client.CallTool(ctx, "read_note", map[string]any{}, mcp.RequestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	content := mcp.ToLLMContent(*result)
	if result.IsError || len(content) != 2 || content[0].Text != "local note" || content[1].Type != "image" || content[1].Data != "AP8B" {
		t.Fatalf("tool result = %+v", result)
	}
}

func TestUserMCPCredentialsStayAtConfiguredOrigin(t *testing.T) {
	t.Parallel()
	var reached atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Store(true)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer source.Close()

	transport, err := mcp.NewStreamableHTTPTransport(mcp.StreamableHTTPTransportOptions{
		URL: source.URL, Headers: map[string]string{"Authorization": "Bearer local-test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer transport.Close()
	client := mcp.NewClient(mcp.ClientOptions{Name: "dex-test", Version: "1", RequestTimeoutMs: 10_000})
	defer client.Close()
	if _, err := client.Connect(t.Context(), transport); err == nil {
		t.Fatal("MCP connection accepted a redirect to another origin")
	}
	if reached.Load() {
		t.Fatal("MCP reached the redirect target")
	}
}
