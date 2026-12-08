package engine

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/acpproc"
	"github.com/recally-io/dex/internal/vault"
)

func TestUserWorkspaceCancellationUnblocksAnActiveAcpTool(t *testing.T) {
	t.Parallel()
	// Keep the turn and the HTTP request alive when the workspace stops.
	workspace, stop := context.WithCancel(t.Context())
	defer stop()
	bridge, err := NewAcpMCP(workspace, "", func(context.Context, GateCall) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(bridge)
	defer server.Close()
	started := make(chan struct{})
	tool := newContextTextTool("wait_for_cancel", "Wait until Dex cancels the tool.", ObjectSchema(nil, map[string]any{}), true,
		func(ctx context.Context, _ TaskContext, _ struct{}) (string, error) {
			close(started)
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
	}, vault.Snapshot{}, "dex", server.URL)
	defer revoke()
	var token string
	for _, env := range grant[0].Env {
		if env.Name == "DEX_MCP_TOKEN" {
			token = env.Value
		}
	}

	const calls = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"wait_for_cancel","arguments":{}}}
`
	clientCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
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

	stop()
	shutdown, cancelShutdown := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancelShutdown()
	if err := server.Config.Shutdown(shutdown); err != nil {
		t.Fatalf("the running tool blocked HTTP drain: %v", err)
	}
	select {
	case err := <-done:
		if err != nil || !strings.Contains(output.String(), "context canceled") {
			t.Fatalf("expected an MCP tool cancellation, got %s (%v)", output.String(), err)
		}
	case <-shutdown.Done():
		t.Fatal("the bridge did not receive the tool cancellation")
	}
}
