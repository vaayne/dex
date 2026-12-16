package engine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	durableenv "github.com/MichaelKinsy/PiG/durable/env"
	"github.com/MichaelKinsy/PiG/durable/harness"
	"github.com/MichaelKinsy/PiG/schema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/recally-io/dex/internal/acpproc"
	"github.com/recally-io/dex/internal/vault"
)

const AcpMCPPath = "/api/acp/mcp"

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

// AcpTools collects the tools and prompt sections that a Bot shares with ACP.
// A registration identifies the implementation. The zero value collects nothing.
type AcpTools struct {
	tools    map[*durable.ToolRegistration]acpMCPTool
	sections map[*durable.PromptSection]struct{}
}

func newAcpTools() AcpTools {
	return AcpTools{
		tools:    make(map[*durable.ToolRegistration]acpMCPTool),
		sections: make(map[*durable.PromptSection]struct{}),
	}
}

// Expose adds an ACP implementation for a native tool registration.
func (a AcpTools) Expose(native *durable.ToolRegistration, tool ContextJSONTool, readOnly bool) *durable.ToolRegistration {
	if a.tools != nil {
		a.tools[native] = acpMCPTool{tool: tool, readOnly: readOnly}
	}
	return native
}

// exposeRich adds a direct ACP tool whose executor returns the native result, with images.
func (a AcpTools) exposeRich(native *durable.ToolRegistration, tool ContextJSONTool, readOnly bool, rich func(context.Context, map[string]any) (durable.ToolExecutionResult, error)) {
	if a.tools != nil {
		a.tools[native] = acpMCPTool{tool: tool, readOnly: readOnly, rich: rich}
	}
}

// ExposeSection shares this prompt section with ACP. It does not share other
// sections with the same key.
func (a AcpTools) ExposeSection(section *durable.PromptSection) *durable.PromptSection {
	if a.sections != nil {
		a.sections[section] = struct{}{}
	}
	return section
}

func (a AcpTools) hasSection(section *durable.PromptSection) bool {
	_, ok := a.sections[section]
	return ok
}

// AcpNative registers a shared implementation and opts it in to ACP.
func (t ContextJSONTool) AcpNative(botID string, tools AcpTools, readOnly bool) *durable.ToolRegistration {
	return tools.Expose(t.Native(botID), t, readOnly)
}

// The shared file tools use Env for file operations. PiG asks for Agent only
// when it detects an image. ACP file reads cannot send images.
type acpFileToolAPI struct{ memoryToolAPI }

func (acpFileToolAPI) Agent(context.Context) (durable.Agent, error) {
	return durable.Agent{}, errors.New("ACP file tools cannot read images; use a UTF-8 text file")
}

// Check the opened file before PiG decodes it with replacement characters.
// Use the same reader so this check and the read see the same file.
func (e confinedFileEnv) OpenBinaryReader(ctx context.Context, path string, opts *durableenv.OpenBinaryReaderOptions) (durableenv.BinaryReader, error) {
	reader, err := e.ExecutionEnv.OpenBinaryReader(ctx, path, opts)
	if _, acp := AcpProjectForTool(ctx); err != nil || !acp {
		return reader, err
	}
	if err := checkAcpTextPrefix(ctx, reader); err != nil {
		_ = reader.Close(context.WithoutCancel(ctx))
		return nil, err
	}
	return reader, nil
}

func checkAcpTextPrefix(ctx context.Context, reader durableenv.BinaryReader) error {
	const limit = 4 << 10
	prefix, err := reader.Read(ctx, 0, limit+1)
	if err != nil {
		return err
	}
	clipped := len(prefix) > limit
	prefix = prefix[:min(len(prefix), limit)]
	for len(prefix) > 0 {
		if clipped && !utf8.FullRune(prefix) {
			break // The prefix can end in the middle of a valid character.
		}
		r, size := utf8.DecodeRune(prefix)
		if r == 0 || r == utf8.RuneError && size == 1 {
			return errors.New("ACP file tools cannot read images or binary files; use a UTF-8 text file")
		}
		prefix = prefix[size:]
	}
	return nil
}

// acpFileTool runs the same confined operation that native tools use.
func acpFileTool(native *durable.ToolRegistration, envFor func(context.Context) (durableenv.ExecutionEnv, error)) ContextJSONTool {
	return NewContextTextTool(native.Name, native.Description, native.Parameters, true, func(ctx context.Context, _ TaskContext, args map[string]any) (string, error) {
		var env durableenv.ExecutionEnv
		if envFor != nil {
			var err error
			env, err = envFor(ctx)
			if err != nil {
				return "", err
			}
		}
		result, err := native.Execute(ctx, args, acpFileToolAPI{memoryToolAPI{env: env}})
		if err != nil {
			return "", err
		}
		parts := make([]string, 0, len(result.Output)+len(result.Diagnostics))
		for _, content := range result.Output {
			text, ok := content.(ai.TextContent)
			if !ok {
				return "", errors.New("ACP file tools require a text result")
			}
			parts = append(parts, text.Text)
		}
		for _, note := range result.Diagnostics {
			parts = append(parts, note.Message)
		}
		text := strings.Join(parts, "\n")
		if isToolError(result) {
			return "", errors.New(text)
		}
		return text, nil
	})
}

type acpMCPTool struct {
	native    *durable.ToolRegistration // Set only for Dex-loaded MCP tools.
	tool      ContextJSONTool
	readOnly  bool
	validator *schema.Validator
	// rich runs a validated call and returns the native result. A tool with rich is also
	// a direct tool on the Dex MCP server.
	rich func(context.Context, map[string]any) (durable.ToolExecutionResult, error)
}

type acpCatalog struct {
	tools    AcpTools
	defaults []*Extension
	registry durable.RegistrySnapshot
}

func (a AcpTools) compile() error {
	for registration, tool := range a.tools {
		if tool.native != nil {
			continue // The upstream server validates third-party schemas.
		}
		validator, err := schema.Compile(tool.tool.schema, schema.CompileOptions{UnresolvedRefs: schema.UnresolvedRefsReject})
		if err != nil {
			return fmt.Errorf("compile ACP tool %s schema: %w", registration.Name, err)
		}
		tool.validator = validator
		a.tools[registration] = tool
	}
	return nil
}

func (c acpCatalog) selectExtensions(edit ExtensionEdit) []*Extension {
	names := make([]string, 0, len(c.defaults)+len(edit.Add))
	for _, extension := range c.defaults {
		names = append(names, extension.Name)
	}
	names = append(names, edit.Add...)
	seen := make(map[string]bool, len(names))
	var selected []*Extension
	for _, name := range names {
		if seen[name] || slices.Contains(edit.Remove, name) {
			continue
		}
		seen[name] = true
		if extension := c.registry.Extension(name); extension != nil {
			selected = append(selected, extension)
		}
	}
	return selected
}

func (c acpCatalog) selectTools(extensions []*Extension) map[string]acpMCPTool {
	selected := make(map[string]acpMCPTool)
	for _, extension := range extensions {
		for _, native := range extension.Tools {
			if tool, ok := c.tools.tools[native]; ok {
				selected[native.Name] = tool
			} else {
				// A later extension replaces the native tool, even without an ACP descriptor.
				delete(selected, native.Name)
			}
		}
	}
	return selected
}

func (c acpCatalog) renderPrompt(ctx context.Context, extensions []*Extension, tools map[string]acpMCPTool, convID int64) (string, error) {
	// As in PiG, a later registration replaces the earlier one. Resolve keys
	// before checking which registrations are shared.
	resolved := harness.NewOrderedMap[*durable.PromptSection]()
	var agent durable.Agent
	for _, extension := range extensions {
		for _, registration := range extension.Tools {
			if _, ok := tools[registration.Name]; ok {
				agent.Tools = append(agent.Tools, registration)
			}
		}
		for _, section := range extension.Sections {
			resolved.Set(section.Key, section)
		}
	}
	var sections []*durable.PromptSection
	for _, section := range resolved.Values() {
		if c.tools.hasSection(section) {
			sections = append(sections, section)
		}
	}
	rendered, err := harness.RenderSections(ctx, sections, durable.PromptInput{ConversationId: durable.ConversationId(convID), Agent: agent}, harness.NewOrderedMap[string](), func(_ error, section *durable.PromptSection) {
		slog.WarnContext(ctx, "skip ACP prompt section", "section", section.Key)
	})
	if err != nil {
		return "", err
	}
	return strings.Join(rendered.Values(), "\n\n"), ctx.Err()
}

type acpMCPGrant struct {
	ctx    context.Context
	server *mcp.Server
}

// AcpMCP serves only active ACP turns. It stores no bearer tokens or grants on disk.
type AcpMCP struct {
	lifetime        context.Context
	url, executable string
	gate            ToolGate
	handler         *mcp.StreamableHTTPHandler
	grants          sync.Map // SHA-256 of the bearer -> acpMCPGrant
}

type acpMCPGrantKey struct{}
type acpToolProjectKey struct{}

// AcpToolProject is the verified Runner location bound to an ACP tool grant.
type AcpToolProject struct {
	RunnerID, Cwd    string
	DefaultWorkspace bool
	Remote           bool
}

// AcpProjectForTool returns the location pinned by the grant, if this is an ACP call.
func AcpProjectForTool(ctx context.Context) (AcpToolProject, bool) {
	project, ok := ctx.Value(acpToolProjectKey{}).(AcpToolProject)
	return project, ok
}

// NewAcpMCP creates the shared ACP grant handler. The App lifetime bounds every grant.
func NewAcpMCP(lifetime context.Context, endpoint string, gate ToolGate) (*AcpMCP, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve Dex MCP bridge: %w", err)
	}
	a := &AcpMCP{lifetime: lifetime, url: endpoint, executable: executable, gate: gate}
	a.handler = mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return r.Context().Value(acpMCPGrantKey{}).(*mcp.Server) //nolint:forcetypeassert // ServeHTTP sets the authorized server.
	}, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, MaxRequestBodyBytes: acpproc.AcpMCPMessageLimit,
		// A reverse proxy can keep the public Host on a loopback listener. ServeHTTP checks the grant first.
		DisableLocalhostProtection: true,
	})
	return a, nil
}

// GrantAcpMCP binds the current Bot's tool catalog and Vault snapshot to a claimed turn.
// When the CLI inserts a steered input, subsequent calls use its source.
func (b *Bots) GrantAcpMCP(ctx context.Context, a *AcpMCP, input Input, botID string, source func() TaskContext, pin *AcpBinding) (func(), error) {
	command, endpoint := a.executable, a.url
	if pin.remote != nil {
		info := pin.remote.client.Info()
		command, endpoint = info.AcpMCPCommand, info.AcpMCPURL
		if command == "" || endpoint == "" {
			return func() {}, nil
		}
	}
	b.mu.Lock()
	resource := b.resources[botID]
	b.mu.Unlock()
	if resource == nil {
		return func() {}, nil
	}
	extensions := resource.acp.selectExtensions(b.inputExtensionEdit(input, ""))
	tools := resource.acp.selectTools(extensions)
	secrets := resource.loaded.Vault
	maps.DeleteFunc(tools, func(name string, tool acpMCPTool) bool {
		return tool.native != nil && secrets.Mask(name) != name
	})
	if len(tools) == 0 {
		return func() {}, nil
	}
	project := AcpToolProject{RunnerID: pin.RunnerID, Cwd: pin.Cwd, DefaultWorkspace: input.Cwd == ""}
	if wd := pin.Workdir; wd.RunnerID != "" {
		project.RunnerID, project.Cwd, project.Remote = wd.RunnerID, wd.Path, true
	}
	ctx = context.WithValue(ctx, acpToolProjectKey{}, project)
	prompt, err := resource.acp.renderPrompt(ctx, extensions, tools, source().ConversationID)
	if err != nil {
		return func() {}, err
	}
	servers, revoke := a.grant(ctx, tools, source, secrets, command, endpoint, b.config.DataDir)
	if len(servers) != 0 {
		pin.MCPServers, pin.DexPrompt, pin.DexRouting = servers, prompt, acpToolRouting(tools)
		var index []string
		for _, server := range resource.loaded.serverInfo() {
			if server.State == "connected" {
				index = append(index, fmt.Sprintf("%s (%d tools)", secrets.Mask(server.Name), len(server.Tools)))
			}
		}
		if len(index) > 0 {
			pin.DexRouting += " Connected user MCP servers: " + strings.Join(index, ", ") + ". Search by server name with tool_search."
		}
	}
	return revoke, nil
}

func (a *AcpMCP) grant(ctx context.Context, tools map[string]acpMCPTool, source func() TaskContext, secrets vault.Snapshot, command, endpoint, dataDir string) ([]AcpMCPServer, func()) {
	if len(tools) == 0 || a.lifetime.Err() != nil {
		return nil, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(a.lifetime, cancel) //nolint:contextcheck // The App can stop independently of the turn.
	server := mcp.NewServer(&mcp.Implementation{Name: "dex", Version: "1"}, &mcp.ServerOptions{
		// MCP 2026-07-28 clients send their version on each request. Older clients use initialize.
		// 2026-07-28 needs a bridge that sends Mcp-Name (dex-agent aligns with the server version).
		SupportedProtocolVersions: []string{"2026-07-28", "2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"},
		// A grant never changes its tools. Advertising listChanged makes 2026 clients such as
		// Claude open a long-lived subscriptions/listen stream, which blocks the stdio bridge
		// because it relays one request at a time.
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
	})
	acpMetaTools{tools: tools, source: source, secrets: secrets, gate: a.gate, dataDir: dataDir}.register(ctx, server)
	random := make([]byte, 32)
	_, _ = rand.Read(random)
	token := acpproc.AcpMCPTokenPrefix + base64.RawURLEncoding.EncodeToString(random)
	hash := sha256.Sum256([]byte(token))
	a.grants.Store(hash, acpMCPGrant{ctx: ctx, server: server})
	return []AcpMCPServer{{Type: "stdio", Name: "dex", Command: command, Args: []string{acpproc.AcpMCPBridge}, Env: []acpMCPEnvVar{
		{Name: "DEX_MCP_URL", Value: endpoint}, {Name: "DEX_MCP_TOKEN", Value: token},
	}}}, func() {
		stop()
		cancel()
		a.grants.Delete(hash)
	}
}

func (a *AcpMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	value, found := a.grants.Load(sha256.Sum256([]byte(token)))
	grant, _ := value.(acpMCPGrant)
	if !bearer || !found || grant.ctx.Err() != nil || a.lifetime.Err() != nil {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "An active ACP turn token is required.", http.StatusUnauthorized)
		return
	}
	a.handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), acpMCPGrantKey{}, grant.server)))
}
