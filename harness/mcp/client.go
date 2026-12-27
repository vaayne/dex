// Package mcp adapts the Go MCP SDK to tool discovery and execution.
package mcp

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const LatestProtocolVersion = "2026-07-28"

type Transport = sdk.Transport

type ClientOptions struct {
	SDK              *sdk.ClientOptions
	ProtocolVersion  string
	Name, Version    string
	RequestTimeoutMs int
}

type RequestOptions struct {
	TimeoutMs int
}

type Client struct {
	protocolVersion string
	client          *sdk.Client
	session         *sdk.ClientSession
	timeout         int
	mu              sync.Mutex
	rawSchemas      map[string]jsontext.Value
}

func NewClient(options ClientOptions) *Client {
	return &Client{
		client:          sdk.NewClient(&sdk.Implementation{Name: options.Name, Version: options.Version}, options.SDK),
		protocolVersion: cmp.Or(options.ProtocolVersion, "2025-11-25"),
		timeout:         options.RequestTimeoutMs,
		rawSchemas:      make(map[string]jsontext.Value),
	}
}

func (c *Client) Connect(ctx context.Context, transport Transport) (*sdk.InitializeResult, error) {
	ctx, cancel := c.deadline(ctx, RequestOptions{})
	defer cancel()
	wrapped := rawSchemaTransport{
		inner: transport,
		store: func(name string, schema jsontext.Value) {
			c.mu.Lock()
			c.rawSchemas[name] = schema.Clone()
			c.mu.Unlock()
		},
	}
	session, err := c.client.Connect(ctx, wrapped, &sdk.ClientSessionOptions{ProtocolVersion: c.protocolVersion})
	if err != nil {
		if ht, ok := transport.(*StreamableHTTPTransport); ok {
			if last := ht.lastTransportError(); last != nil && !errors.Is(err, last) {
				err = errors.Join(err, last)
			}
		}
		return nil, err
	}
	c.session = session
	return session.InitializeResult(), nil
}

type rawSchemaTransport struct {
	inner Transport
	store func(name string, schema jsontext.Value)
}

func (t rawSchemaTransport) Connect(ctx context.Context) (sdk.Connection, error) {
	conn, err := t.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return rawSchemaConn{Connection: conn, store: t.store}, nil
}

type rawSchemaConn struct {
	sdk.Connection
	store func(name string, schema jsontext.Value)
}

func (c rawSchemaConn) Read(ctx context.Context) (jsonrpc.Message, error) {
	msg, err := c.Connection.Read(ctx)
	if err != nil {
		return msg, err
	}
	if resp, ok := msg.(*jsonrpc.Response); ok && len(resp.Result) > 0 {
		var list struct {
			Tools []struct {
				Name        string         `json:"name"`
				InputSchema jsontext.Value `json:"inputSchema"`
			} `json:"tools"`
		}
		if json.Unmarshal(resp.Result, &list) == nil {
			for _, tool := range list.Tools {
				if tool.Name != "" && len(tool.InputSchema) > 0 {
					c.store(tool.Name, tool.InputSchema)
				}
			}
		}
	}
	return msg, nil
}

func (c *Client) Close() error {
	if c.session != nil {
		return c.session.Close()
	}
	return nil
}

func (c *Client) deadline(ctx context.Context, options RequestOptions) (context.Context, context.CancelFunc) {
	if ms := cmp.Or(options.TimeoutMs, c.timeout); ms > 0 {
		return context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
	}
	return context.WithCancel(ctx)
}

type Tool struct {
	Name, Description string
	InputSchema       jsontext.Value
}

func (c *Client) ListTools(ctx context.Context, options RequestOptions) ([]Tool, error) {
	ctx, cancel := c.deadline(ctx, options)
	defer cancel()
	var tools []Tool
	for tool, err := range c.session.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		raw := c.rawSchemas[tool.Name]
		c.mu.Unlock()
		if len(raw) == 0 {
			raw, err = json.Marshal(tool.InputSchema)
			if err != nil {
				return nil, err
			}
		}
		tools = append(tools, Tool{Name: tool.Name, Description: tool.Description, InputSchema: raw})
	}
	return tools, nil
}

func (c *Client) CallTool(ctx context.Context, name string, args any, options RequestOptions) (*sdk.CallToolResult, error) {
	ctx, cancel := c.deadline(ctx, options)
	defer cancel()
	return c.session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
}

type LLMContent struct {
	Type, Text, Data, MimeType string
}

func ToLLMContent(result sdk.CallToolResult) []LLMContent {
	var blocks []LLMContent
	for _, content := range result.Content {
		switch v := content.(type) {
		case *sdk.TextContent:
			blocks = append(blocks, LLMContent{Type: "text", Text: v.Text})
		case *sdk.ImageContent:
			blocks = append(blocks, LLMContent{Type: "image", Data: base64.StdEncoding.EncodeToString(v.Data), MimeType: v.MIMEType})
		case *sdk.EmbeddedResource:
			if resource := v.Resource; resource != nil {
				switch {
				case resource.Blob == nil:
					blocks = append(blocks, LLMContent{Type: "text", Text: resource.Text})
				case strings.HasPrefix(strings.ToLower(resource.MIMEType), "image/"):
					blocks = append(blocks, LLMContent{Type: "image", Data: base64.StdEncoding.EncodeToString(resource.Blob), MimeType: resource.MIMEType})
				default:
					blocks = append(blocks, LLMContent{Type: "text", Text: resource.URI})
				}
			}
		case *sdk.ResourceLink:
			blocks = append(blocks, LLMContent{Type: "text", Text: v.URI})
		}
	}
	if len(blocks) == 0 && result.StructuredContent != nil {
		if raw, err := json.Marshal(result.StructuredContent); err == nil {
			blocks = append(blocks, LLMContent{Type: "text", Text: string(raw)})
		}
	}
	return blocks
}

type Fetcher interface {
	Do(*http.Request) (*http.Response, error)
}

type HTTPError struct {
	Status int
}

func (e *HTTPError) Error() string { return fmt.Sprintf("MCP HTTP status %d", e.Status) }

type StreamableHTTPTransportOptions struct {
	URL     string
	Headers map[string]string
	Fetch   Fetcher
}

type StreamableHTTPTransport struct {
	sdk.StreamableClientTransport
	mu      sync.Mutex
	conn    sdk.Connection
	closed  bool
	lastErr error
}

func (t *StreamableHTTPTransport) recordError(err error) {
	if err == nil {
		return
	}
	t.mu.Lock()
	t.lastErr = err
	t.mu.Unlock()
}

func (t *StreamableHTTPTransport) lastTransportError() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastErr
}

type httpRoundTripper func(*http.Request) (*http.Response, error)

func (f httpRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func NewStreamableHTTPTransport(options StreamableHTTPTransportOptions) (*StreamableHTTPTransport, error) {
	u, err := url.Parse(options.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("invalid MCP HTTP endpoint")
	}
	if u.Path == "" {
		u.Path = "/"
	}
	endpoint := u.String()
	t := &StreamableHTTPTransport{}
	client := &http.Client{Transport: httpRoundTripper(func(req *http.Request) (*http.Response, error) {
		req = req.Clone(req.Context())
		for key, value := range options.Headers {
			req.Header.Set(key, value)
		}
		var response *http.Response
		var err error
		if options.Fetch != nil {
			response, err = options.Fetch.Do(req)
		} else {
			response, err = http.DefaultTransport.RoundTrip(req)
		}
		if err == nil && req.Method == http.MethodPost && response.StatusCode >= 400 && req.Header.Get("Mcp-Session-Id") == "" {
			_ = response.Body.Close()
			err = &HTTPError{Status: response.StatusCode}
			t.recordError(err)
			return nil, err
		}
		if err != nil {
			t.recordError(err)
		}
		return response, err
	})}
	t.StreamableClientTransport = sdk.StreamableClientTransport{
		Endpoint: endpoint, HTTPClient: client, DisableStandaloneSSE: true,
	}
	return t, nil
}

func (t *StreamableHTTPTransport) Connect(ctx context.Context) (sdk.Connection, error) {
	conn, err := t.StreamableClientTransport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		_ = conn.Close()
		return nil, context.Canceled
	}
	t.conn = conn
	return conn, nil
}

func (t *StreamableHTTPTransport) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	if t.conn != nil {
		return t.conn.Close()
	}
	return nil
}

type StdioTransportOptions struct {
	Command, Cwd, Stderr string
	Args                 []string
	Env                  map[string]string
	InheritEnv           *bool
}

type StdioTransport struct{ options StdioTransportOptions }

func NewStdioTransport(options StdioTransportOptions) *StdioTransport {
	return &StdioTransport{options: options}
}

func (t *StdioTransport) Connect(ctx context.Context) (sdk.Connection, error) {
	options := t.options
	command := options.Command
	if !filepath.IsAbs(command) && filepath.Base(command) != command && options.Cwd != "" {
		command = filepath.Join(options.Cwd, command)
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), command, options.Args...) //nolint:gosec // launches configured MCP stdio server
	cmd.Dir = options.Cwd
	if options.InheritEnv != nil && !*options.InheritEnv {
		cmd.Env = []string{}
	} else {
		cmd.Env = cmd.Environ()
	}
	for key, value := range options.Env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	if options.Stderr == "inherit" {
		cmd.Stderr = os.Stderr
	}
	return (&sdk.CommandTransport{Command: cmd}).Connect(ctx)
}

// OnClose calls notify once the established transport has finished.
func (c *Client) OnClose(notify func()) {
	session := c.session
	if session == nil {
		return
	}
	go func() {
		_ = session.Wait()
		notify()
	}()
}

// Session gives access to resources, prompts and subscriptions on the same connection.
// Call Connect first. Pass a context with a deadline for direct SDK operations.
func (c *Client) Session() *sdk.ClientSession { return c.session }

// SDK exposes the client for middleware and custom method registration before Connect.
func (c *Client) SDK() *sdk.Client { return c.client }
