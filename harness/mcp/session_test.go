package mcp_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/vaayne/dex/harness/mcp"
)

func TestClientSessionResourcesAndPrompts(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	server := sdk.NewServer(&sdk.Implementation{Name: "library", Version: "1"}, &sdk.ServerOptions{
		PageSize:           1,
		SubscribeHandler:   func(context.Context, *sdk.SubscribeRequest) error { return nil },
		UnsubscribeHandler: func(context.Context, *sdk.UnsubscribeRequest) error { return nil },
	})
	read := func(_ context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
		return &sdk.ReadResourceResult{Contents: []*sdk.ResourceContents{{URI: req.Params.URI, Text: "chapter"}}}, nil
	}
	for _, name := range []string{"a", "b"} {
		server.AddResource(&sdk.Resource{URI: "book://library/" + name, Name: name}, read)
	}
	server.AddResourceTemplate(&sdk.ResourceTemplate{URITemplate: "book://archive/{id}", Name: "archive"}, read)
	server.AddPrompt(&sdk.Prompt{Name: "summarize"}, func(context.Context, *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
		return &sdk.GetPromptResult{Messages: []*sdk.PromptMessage{{Role: "user", Content: &sdk.TextContent{Text: "summarize"}}}}, nil
	})
	left, right := sdk.NewInMemoryTransports()
	peer, err := server.Connect(ctx, left, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	updates := make(chan string, 1)
	client := mcp.NewClient(mcp.ClientOptions{Name: "reader", Version: "1", SDK: &sdk.ClientOptions{
		ResourceUpdatedHandler: func(_ context.Context, req *sdk.ResourceUpdatedNotificationRequest) { updates <- req.Params.URI },
	}})
	defer client.Close()
	if _, err := client.Connect(ctx, right); err != nil {
		t.Fatal(err)
	}
	session := client.Session()
	var count int
	for _, err := range session.Resources(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		count++
	}
	if count != 2 {
		t.Fatalf("resources across pages: %d", count)
	}
	templates, err := session.ListResourceTemplates(ctx, nil)
	if err != nil || len(templates.ResourceTemplates) != 1 {
		t.Fatalf("templates: %+v, %v", templates, err)
	}
	item, err := session.ReadResource(ctx, &sdk.ReadResourceParams{URI: "book://archive/42"})
	if err != nil || len(item.Contents) != 1 || item.Contents[0].Text != "chapter" {
		t.Fatalf("archive: %+v, %v", item, err)
	}
	prompts, err := session.ListPrompts(ctx, nil)
	if err != nil || len(prompts.Prompts) != 1 {
		t.Fatalf("prompts: %+v, %v", prompts, err)
	}
	prompt, err := session.GetPrompt(ctx, &sdk.GetPromptParams{Name: prompts.Prompts[0].Name})
	if err != nil || len(prompt.Messages) != 1 || prompt.Messages[0].Role != "user" {
		t.Fatalf("prompt: %+v, %v", prompt, err)
	}
	const uri = "book://library/a"
	if err := session.Subscribe(ctx, &sdk.SubscribeParams{URI: uri}); err != nil {
		t.Fatal(err)
	}
	if err := server.ResourceUpdated(ctx, &sdk.ResourceUpdatedNotificationParams{URI: uri}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-updates:
		if got != uri {
			t.Fatalf("update for %s", got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := session.Unsubscribe(ctx, &sdk.UnsubscribeParams{URI: uri}); err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	client.OnClose(func() { close(closed) })
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := session.ListPrompts(ctx, nil); err == nil {
		t.Fatal("request succeeded after disconnect")
	}
}

func TestClientHandlesRequestsAndCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	server := sdk.NewServer(&sdk.Implementation{Name: "server", Version: "1"}, nil)
	started, stopped := make(chan struct{}), make(chan struct{})
	server.AddTool(&sdk.Tool{Name: "block", InputSchema: map[string]any{"type": "object"}}, func(run context.Context, _ *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		close(started)
		select {
		case <-run.Done():
			close(stopped)
			return nil, run.Err()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	left, right := sdk.NewInMemoryTransports()
	peer, err := server.Connect(ctx, left, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	client := mcp.NewClient(mcp.ClientOptions{Name: "guest", Version: "1", SDK: &sdk.ClientOptions{
		ElicitationHandler: func(context.Context, *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
			return &sdk.ElicitResult{Action: "decline"}, nil
		},
	}})
	defer client.Close()
	if _, err := client.Connect(ctx, right); err != nil {
		t.Fatal(err)
	}
	run, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() {
		_, err := client.CallTool(run, "block", nil, mcp.RequestOptions{})
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	answer, err := peer.Elicit(ctx, &sdk.ElicitParams{Message: "read a file"})
	if err != nil || answer.Action != "decline" {
		t.Fatalf("host response %+v %v", answer, err)
	}
	stop()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("request: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("server did not stop")
	}
	if err := client.Session().Ping(ctx, nil); err != nil {
		t.Fatal(err)
	}
}

func TestSessionOverStdioAndSSE(t *testing.T) {
	t.Parallel()
	server := sdk.NewServer(&sdk.Implementation{Name: "library", Version: "1"}, nil)
	server.AddResource(&sdk.Resource{URI: "book://library/a", Name: "a"}, func(_ context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
		return &sdk.ReadResourceResult{Contents: []*sdk.ResourceContents{{URI: req.Params.URI, Text: "chapter"}}}, nil
	})
	if os.Getenv("HARNESS_TEST_MCP_STDIO") == "1" {
		if err := server.Run(t.Context(), &sdk.StdioTransport{}); err != nil {
			t.Fatal(err)
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	endpoint := httptest.NewServer(sdk.NewSSEHandler(func(*http.Request) *sdk.Server { return server }, nil))
	defer endpoint.Close()
	for name, transport := range map[string]mcp.Transport{
		"stdio": mcp.NewStdioTransport(mcp.StdioTransportOptions{Command: exe, Args: []string{"-test.run=^TestSessionOverStdioAndSSE$"}, InheritEnv: new(false), Env: map[string]string{"HARNESS_TEST_MCP_STDIO": "1"}}),
		"sse":   &sdk.SSEClientTransport{Endpoint: endpoint.URL},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			client := mcp.NewClient(mcp.ClientOptions{Name: "reader", Version: "1"})
			if _, err := client.Connect(ctx, transport); err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			item, err := client.Session().ReadResource(ctx, &sdk.ReadResourceParams{URI: "book://library/a"})
			if err != nil || len(item.Contents) != 1 || item.Contents[0].Text != "chapter" {
				t.Fatalf("read: %+v, %v", item, err)
			}
		})
	}
}

func TestClientCustomRequest(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	type query struct {
		sdk.ParamsBase
		ID string `json:"id"`
	}
	type title struct {
		sdk.ResultBase
		Name string `json:"name"`
	}
	const method = "books/title"
	server := sdk.NewServer(&sdk.Implementation{Name: "library", Version: "1"}, nil)
	if err := sdk.AddReceivingCustomMethod(server, method, func(_ context.Context, _ *sdk.ServerSession, q *query) (*title, error) {
		return &title{Name: "book " + q.ID}, nil
	}); err != nil {
		t.Fatal(err)
	}
	left, right := sdk.NewInMemoryTransports()
	peer, err := server.Connect(ctx, left, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	client := mcp.NewClient(mcp.ClientOptions{Name: "guest", Version: "1", ProtocolVersion: mcp.LatestProtocolVersion})
	defer client.Close()
	if err := sdk.AddSendingCustomMethod[*query, *title](client.SDK(), method); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Connect(ctx, right); err != nil {
		t.Fatal(err)
	}
	result, err := sdk.CallCustomMethod[*query, *title](ctx, client.Session(), method, &query{ID: "10"})
	if err != nil || result.Name != "book 10" {
		t.Fatalf("extension: %+v, %v", result, err)
	}
	if _, err := sdk.CallCustomMethod[*query, *title](ctx, client.Session(), "books/unknown", &query{}); err == nil {
		t.Fatal("unregistered request succeeded")
	}
}
