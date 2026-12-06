package engine

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/MichaelKinsy/PiG/schema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/recally-io/dex/internal/vault"
)

const (
	AcpMCPPath        = "/api/acp/mcp"
	AcpMCPTokenPrefix = "dex_at_"
	AcpMCPBridge      = "acp-mcp-bridge"
	acpDefaultTimeout = 30 * time.Minute
)

// AcpMCPServer is an ACP stdio MCP server declaration.
type AcpMCPServer struct {
	Type    string         `json:"type"`
	Name    string         `json:"name"`
	Command string         `json:"command"`
	Args    []string       `json:"args"`
	Env     []acpMCPEnvVar `json:"env"`
}

type acpMCPEnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// AcpReadTool allows one read-only tool in inputs that select one of its native extensions.
type AcpReadTool struct {
	Tool       ContextJSONTool
	Extensions []string
}

type acpMCPTool struct {
	AcpReadTool
	validator *schema.Validator
}

type acpMCPGrant struct {
	ctx    context.Context
	server *mcp.Server
}

// AcpMCP serves only current local ACP turns. It stores no bearer tokens or grants on disk.
type AcpMCP struct {
	url, executable string
	timeout         time.Duration
	gate            ToolGate
	selectTools     func(Input) ExtensionEdit
	tools           []acpMCPTool
	handler         *mcp.StreamableHTTPHandler
	grants          sync.Map // SHA-256 of the bearer -> acpMCPGrant
}

type acpMCPGrantKey struct{}

// NewAcpMCP compiles the schemas of the explicit read-only allowlist at startup.
func NewAcpMCP(endpoint string, timeout time.Duration, gate ToolGate, selectTools func(Input) ExtensionEdit, tools ...AcpReadTool) (*AcpMCP, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve Dex MCP bridge: %w", err)
	}
	a := &AcpMCP{url: endpoint, executable: executable, timeout: cmp.Or(timeout, acpDefaultTimeout), gate: gate, selectTools: selectTools}
	for _, tool := range tools {
		validator, err := schema.Compile(tool.Tool.schema, schema.CompileOptions{UnresolvedRefs: schema.UnresolvedRefsReject})
		if err != nil {
			return nil, fmt.Errorf("compile ACP tool %s schema: %w", tool.Tool.name, err)
		}
		a.tools = append(a.tools, acpMCPTool{AcpReadTool: tool, validator: validator})
	}
	a.handler = mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return r.Context().Value(acpMCPGrantKey{}).(*mcp.Server) //nolint:forcetypeassert // ServeHTTP sets the authorized server.
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return a, nil
}

// GrantAcpMCP binds the bearer and the Bot's Vault snapshot to a claimed turn.
func (b *Bots) GrantAcpMCP(ctx context.Context, a *AcpMCP, input Input, source TaskContext) ([]AcpMCPServer, func()) {
	b.mu.Lock()
	resource := b.resources[source.BotID]
	b.mu.Unlock()
	if resource == nil {
		return nil, func() {}
	}
	return a.grant(ctx, input, source, resource.loaded.Vault)
}

func (a *AcpMCP) grant(ctx context.Context, input Input, source TaskContext, secrets vault.Snapshot) ([]AcpMCPServer, func()) {
	edit := a.selectTools(input)
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	var server *mcp.Server
	for _, tool := range a.tools {
		if !slices.ContainsFunc(tool.Extensions, func(name string) bool {
			return slices.Contains(edit.Add, name) && !slices.Contains(edit.Remove, name)
		}) {
			continue
		}
		if server == nil {
			server = mcp.NewServer(&mcp.Implementation{Name: "dex", Version: "1"}, &mcp.ServerOptions{
				// The stdio bridge forwards the initialize and initialized messages of MCP 2025.
				SupportedProtocolVersions: []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"},
			})
		}
		server.AddTool(&mcp.Tool{Name: tool.Tool.name, Description: tool.Tool.description, InputSchema: tool.Tool.schema,
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, a.handlerFor(ctx, tool, source, secrets))
	}
	if server == nil {
		cancel()
		return nil, func() {}
	}
	random := make([]byte, 32)
	_, _ = rand.Read(random)
	token := AcpMCPTokenPrefix + base64.RawURLEncoding.EncodeToString(random)
	hash := sha256.Sum256([]byte(token))
	a.grants.Store(hash, acpMCPGrant{ctx: ctx, server: server})
	return []AcpMCPServer{{Type: "stdio", Name: "dex", Command: a.executable, Args: []string{AcpMCPBridge}, Env: []acpMCPEnvVar{
		{Name: "DEX_MCP_URL", Value: a.url}, {Name: "DEX_MCP_TOKEN", Value: token},
	}}}, func() {
		cancel()
		a.grants.Delete(hash)
	}
}

func (a *AcpMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	value, found := a.grants.Load(sha256.Sum256([]byte(token)))
	grant, _ := value.(acpMCPGrant)
	if !found || grant.ctx.Err() != nil {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "An active ACP turn token is required.", http.StatusUnauthorized)
		return
	}
	a.handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), acpMCPGrantKey{}, grant.server)))
}

func (a *AcpMCP) handlerFor(turnCtx context.Context, tool acpMCPTool, source TaskContext, secrets vault.Snapshot) mcp.ToolHandler {
	return func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		// The SDK masks HTTP request cancellation for the MCP versions this bridge uses.
		text, err := a.call(turnCtx, tool, source, req)
		if err != nil {
			text = err.Error()
		}
		return &mcp.CallToolResult{
			IsError: err != nil,
			Content: []mcp.Content{&mcp.TextContent{Text: secrets.Mask(text)}},
		}, nil
	}
}

func (a *AcpMCP) call(ctx context.Context, tool acpMCPTool, source TaskContext, req *mcp.CallToolRequest) (string, error) {
	var args map[string]any
	if len(req.Params.Arguments) == 0 {
		args = make(map[string]any)
	} else if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
		return "", errors.New("tool arguments must be a JSON object")
	}
	if valid, err := tool.validator.Check(args); err != nil || !valid {
		return "", errors.New("tool arguments do not match the tool schema")
	}
	invoke, err := tool.Tool.decode(args)
	if err != nil {
		return "", err
	}
	digest, err := ArgumentsDigest(args)
	if err != nil {
		return "", err
	}
	// A previous call must not count as the call that uses the Owner's approval.
	source.Key = source.BotID + "/acp:" + source.SourceRequestID + ":" + uuid.NewV4().String()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	block, err := a.gate(ctx, GateCall{Tool: tool.Tool.name, Arguments: args, Digest: digest, botID: source.BotID,
		context: func(context.Context) (TaskContext, error) { return source, nil }})
	if err != nil {
		return "", err
	}
	if block != "" {
		return "", errors.New(block)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return invoke(ctx, source)
}
