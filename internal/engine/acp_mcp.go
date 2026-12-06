package engine

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
	"github.com/MichaelKinsy/PiG/schema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/recally-io/dex/internal/runner"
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

// AcpTools collects explicit ACP descriptors during assembly of one Bot's extensions.
// The registration identifies the concrete implementation, even when names collide.
type AcpTools map[*durable.ToolRegistration]acpMCPTool

// Expose adds an ACP implementation for a native registration. A nil catalog collects nothing.
func (tools AcpTools) Expose(native *durable.ToolRegistration, tool ContextJSONTool, readOnly bool) *durable.ToolRegistration {
	if tools != nil {
		tools[native] = acpMCPTool{tool: tool, readOnly: readOnly}
	}
	return native
}

// AcpNative registers a shared implementation and opts it in to ACP.
func (t ContextJSONTool) AcpNative(botID string, tools AcpTools, readOnly bool) *durable.ToolRegistration {
	return tools.Expose(t.Native(botID), t, readOnly)
}

type acpMCPTool struct {
	tool      ContextJSONTool
	readOnly  bool
	validator *schema.Validator
}

type acpCatalog struct {
	tools    AcpTools
	defaults []*Extension
	registry durable.RegistrySnapshot
}

func (tools AcpTools) compile() error {
	for registration, tool := range tools {
		validator, err := schema.Compile(tool.tool.schema, schema.CompileOptions{UnresolvedRefs: schema.UnresolvedRefsReject})
		if err != nil {
			return fmt.Errorf("compile ACP tool %s schema: %w", registration.Name, err)
		}
		tool.validator = validator
		tools[registration] = tool
	}
	return nil
}

func (c acpCatalog) extensions(edit ExtensionEdit) ([]*Extension, []string) {
	state := &harness.AgentState{Extensions: &harness.ExtensionSelection{Add: edit.Add, Remove: slices.Concat(edit.Remove, edit.RemoveWhenIdle)}}
	agent := harness.ResolveAgent(state, c.registry, durable.Settings{Extensions: c.defaults}, func(error, string) {})
	agent.Extensions = append(agent.Extensions, c.registry.Extension(acpExtensionName))
	names := make([]string, 0, len(agent.Extensions))
	for _, extension := range agent.Extensions {
		names = append(names, extension.Name)
	}
	return agent.Extensions, names
}

func (c acpCatalog) requestTools(state *harness.AgentState, messages []ai.Message) map[string]acpMCPTool {
	agent := harness.ResolveAgent(state, c.registry, durable.Settings{Extensions: c.defaults}, func(error, string) {})
	offered := ai.GetCurrentTools(messages)
	selected := make(map[string]acpMCPTool)
	for _, registration := range agent.Tools {
		if tool, ok := c.tools[registration]; ok && slices.ContainsFunc(offered, func(s ai.ToolSchema) bool { return s.Name == registration.Name }) {
			selected[registration.Name] = tool
		}
	}
	return selected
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
	handler         *mcp.StreamableHTTPHandler
	grants          sync.Map // SHA-256 of the bearer -> acpMCPGrant
}

type acpMCPGrantKey struct{}
type acpToolProjectKey struct{}

// AcpToolProject is the verified local location bound to an ACP tool grant.
type AcpToolProject struct {
	RunnerID, Cwd    string
	DefaultWorkspace bool
}

// AcpProjectForTool returns the location pinned by the grant, if this is an ACP call.
func AcpProjectForTool(ctx context.Context) (AcpToolProject, bool) {
	project, ok := ctx.Value(acpToolProjectKey{}).(AcpToolProject)
	return project, ok
}

// NewAcpMCP creates the local ACP grant endpoint.
func NewAcpMCP(endpoint string, timeout time.Duration, gate ToolGate) (*AcpMCP, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve Dex MCP bridge: %w", err)
	}
	a := &AcpMCP{url: endpoint, executable: executable, timeout: cmp.Or(timeout, acpDefaultTimeout), gate: gate}
	a.handler = mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return r.Context().Value(acpMCPGrantKey{}).(*mcp.Server) //nolint:forcetypeassert // ServeHTTP sets the authorized server.
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return a, nil
}

// GrantAcpMCP binds the current Bot's tool catalog and Vault snapshot to a claimed turn.
func (b *Bots) GrantAcpMCP(ctx context.Context, a *AcpMCP, request AcpRequest, pin AcpBinding) ([]AcpMCPServer, func()) {
	b.mu.Lock()
	resource := b.resources[request.Ref.BotID]
	b.mu.Unlock()
	if resource == nil || request.Target == nil || request.Target.RunnerID != runner.LocalID {
		return nil, func() {}
	}
	ctx = context.WithValue(ctx, acpToolProjectKey{}, AcpToolProject{RunnerID: pin.RunnerID, Cwd: pin.Cwd, DefaultWorkspace: request.Target.Cwd == ""})
	source := TaskContext{BotID: request.Ref.BotID, ConversationID: request.Ref.ID, SourceRequestID: request.RequestID, RunInputIDs: []string{request.RequestID}}
	return a.grant(ctx, request.tools, source, resource.loaded.Vault)
}

func (a *AcpMCP) grant(ctx context.Context, tools map[string]acpMCPTool, source TaskContext, secrets vault.Snapshot) ([]AcpMCPServer, func()) {
	if len(tools) == 0 {
		return nil, func() {}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	server := mcp.NewServer(&mcp.Implementation{Name: "dex", Version: "1"}, &mcp.ServerOptions{
		// The stdio bridge forwards the initialize and initialized messages of MCP 2025.
		SupportedProtocolVersions: []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"},
	})
	for name, tool := range tools {
		entry := &mcp.Tool{Name: name, Description: tool.tool.description, InputSchema: tool.tool.schema}
		if tool.readOnly {
			entry.Annotations = &mcp.ToolAnnotations{ReadOnlyHint: true}
		}
		server.AddTool(entry, a.handlerFor(ctx, tool, source, secrets))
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
		switch {
		case err != nil:
			text = secrets.Mask(err.Error())
		case !tool.tool.jsonResult:
			text = secrets.Mask(text)
		case secrets.HasMask():
			text, err = maskAcpJSON(text, secrets)
			if err != nil {
				// A JSON error can include part of the original result.
				text = "Could not mask the JSON tool result."
			}
		}
		return &mcp.CallToolResult{
			IsError: err != nil,
			Content: []mcp.Content{&mcp.TextContent{Text: text}},
		}, nil
	}
}

// Mask decoded strings because JSON escapes can hide parts of a Vault value.
func maskAcpJSON(text string, secrets vault.Snapshot) (string, error) {
	dec := jsontext.NewDecoder(strings.NewReader(text))
	var out strings.Builder
	enc := jsontext.NewEncoder(&out)
	for {
		token, err := dec.ReadToken()
		if errors.Is(err, io.EOF) {
			return strings.TrimSuffix(out.String(), "\n"), nil
		}
		if err != nil {
			return "", err
		}
		if token.Kind() == '"' {
			token = jsontext.String(secrets.Mask(token.String()))
		}
		if err := enc.WriteToken(token); err != nil {
			return "", err
		}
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
	invoke, err := tool.tool.decode(args)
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
	block, err := a.gate(ctx, GateCall{Tool: tool.tool.name, Arguments: args, Digest: digest, botID: source.BotID,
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
