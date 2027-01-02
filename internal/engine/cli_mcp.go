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
	"sync/atomic"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	durableenv "github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/harness/schema"
	"github.com/vaayne/dex/internal/cliproc"
	"github.com/vaayne/dex/internal/vault"
)

const CLIMCPPath = "/api/cli/mcp"

type cliBridge struct {
	command, url, token string
	prompt              cliPromptSections
	routing             string
	used                func() bool
}

// CLITools collects the tools and prompt sections that a Bot shares with CLI.
// A registration identifies the implementation. The zero value collects nothing.
type CLITools struct {
	tools    map[*durable.ToolRegistration]cliMCPTool
	sections map[*durable.PromptSection]struct{}
}

func newCLITools() CLITools {
	return CLITools{
		tools:    make(map[*durable.ToolRegistration]cliMCPTool),
		sections: make(map[*durable.PromptSection]struct{}),
	}
}

// Expose adds a CLI implementation for a native tool registration.
func (a CLITools) Expose(native *durable.ToolRegistration, tool ContextJSONTool, readOnly bool) *durable.ToolRegistration {
	if a.tools != nil {
		a.tools[native] = cliMCPTool{tool: tool, readOnly: readOnly}
	}
	return native
}

// exposeRich adds a direct CLI tool whose executor returns the native result, with images.
func (a CLITools) exposeRich(native *durable.ToolRegistration, tool ContextJSONTool, readOnly bool, rich func(context.Context, TaskContext, map[string]any) (durable.ToolExecutionResult, error)) {
	if a.tools != nil {
		a.tools[native] = cliMCPTool{tool: tool, readOnly: readOnly, direct: true, rich: rich}
	}
}

// RegisterContext binds the same context-aware handler to native and CLI calls.
func (a CLITools) RegisterContext(botID string, registration *durable.ToolRegistration, readOnly bool, invoke func(context.Context, TaskContext, map[string]any) (durable.ToolExecutionResult, error)) {
	registration.Execute = BindTool(botID, func(ctx context.Context, raw any, call ToolCall) (durable.ToolExecutionResult, error) {
		args, err := durable.FromJSONValue[map[string]any](raw)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		source, err := call.Context(ctx)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		return invoke(ctx, source, args)
	})
	if a.tools != nil {
		a.tools[registration] = cliMCPTool{
			tool:     ContextJSONTool{description: registration.Description, schema: registration.Parameters},
			readOnly: readOnly,
			rich:     invoke,
		}
	}
}

// ExposeSection shares this prompt section with CLI. It does not share other
// sections with the same key.
func (a CLITools) ExposeSection(section *durable.PromptSection) *durable.PromptSection {
	if a.sections != nil {
		a.sections[section] = struct{}{}
	}
	return section
}

func (a CLITools) hasSection(section *durable.PromptSection) bool {
	_, ok := a.sections[section]
	return ok
}

// CLINative registers a shared implementation and opts it in to CLI.
func (t ContextJSONTool) CLINative(botID string, tools CLITools, readOnly bool) *durable.ToolRegistration {
	return tools.Expose(t.Native(botID), t, readOnly)
}

// The shared file tools use Env for file operations. PiG asks for Agent only
// when it detects an image. CLI file reads cannot send images.
type cliFileToolAPI struct {
	memoryToolAPI
	id durable.ConversationID
}

func (a cliFileToolAPI) ConversationID() durable.ConversationID { return a.id }

func (cliFileToolAPI) Agent(context.Context) (durable.Agent, error) {
	return durable.Agent{}, errors.New("CLI file tools cannot read images; use a UTF-8 text file")
}

// Check the opened file before PiG decodes it with replacement characters.
// Use the same reader so this check and the read see the same file.
func (e confinedFileEnv) OpenBinaryReader(ctx context.Context, path string, opts *durableenv.OpenBinaryReaderOptions) (durableenv.BinaryReader, error) {
	reader, err := e.ExecutionEnv.OpenBinaryReader(ctx, path, opts)
	if _, cli := CLIWorkdirForTool(ctx); err != nil || !cli {
		return reader, err
	}
	if err := checkCLITextPrefix(ctx, reader); err != nil {
		_ = reader.Close(context.WithoutCancel(ctx))
		return nil, err
	}
	return reader, nil
}

func checkCLITextPrefix(ctx context.Context, reader durableenv.BinaryReader) error {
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
			return errors.New("CLI file tools cannot read images or binary files; use a UTF-8 text file")
		}
		prefix = prefix[size:]
	}
	return nil
}

// cliFileTool runs the same confined operation that native tools use.
func cliFileTool(native *durable.ToolRegistration, envFor func(context.Context) (durableenv.ExecutionEnv, error)) ContextJSONTool {
	return NewContextTextTool(native.Name, native.Description, native.Parameters, true, func(ctx context.Context, source TaskContext, args map[string]any) (string, error) {
		var env durableenv.ExecutionEnv
		if envFor != nil {
			var err error
			env, err = envFor(ctx)
			if err != nil {
				return "", err
			}
		}
		result, err := native.Execute(ctx, args, cliFileToolAPI{memoryToolAPI{env: env}, durable.ConversationID(source.ConversationID)})
		if err != nil {
			return "", err
		}
		parts := make([]string, 0, len(result.Output)+len(result.Diagnostics))
		for _, content := range result.Output {
			text, ok := content.(ai.TextContent)
			if !ok {
				return "", errors.New("CLI file tools require a text result")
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

type cliMCPTool struct {
	available func(context.Context) bool
	native    *durable.ToolRegistration // Set only for Dex-loaded MCP tools.
	tool      ContextJSONTool
	readOnly  bool
	direct    bool
	validator *schema.Validator
	// rich runs a validated call and returns the native result.
	rich func(context.Context, TaskContext, map[string]any) (durable.ToolExecutionResult, error)
}

type cliCatalog struct {
	tools    CLITools
	defaults []*Extension
	registry durable.RegistrySnapshot
}

func (a CLITools) compile() error {
	for registration, tool := range a.tools {
		if tool.native != nil {
			continue // The upstream server validates third-party schemas.
		}
		validator, err := schema.Compile(tool.tool.schema)
		if err != nil {
			return fmt.Errorf("compile CLI tool %s schema: %w", registration.Name, err)
		}
		tool.validator = validator
		a.tools[registration] = tool
	}
	return nil
}

func (c cliCatalog) selectExtensions(edit ExtensionEdit) []*Extension {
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

func (c cliCatalog) selectTools(extensions []*Extension) map[string]cliMCPTool {
	selected := make(map[string]cliMCPTool)
	for _, extension := range extensions {
		for _, native := range extension.Tools {
			if tool, ok := c.tools.tools[native]; ok {
				tool.available = native.Available
				selected[native.Name] = tool
			} else {
				// A later extension replaces the native tool, even without a CLI descriptor.
				delete(selected, native.Name)
			}
		}
	}
	return selected
}

type cliPromptSections struct {
	dex, role, memory, session []string
}

func (c cliCatalog) renderPrompt(ctx context.Context, extensions []*Extension, tools map[string]cliMCPTool, convID int64) (cliPromptSections, error) {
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
	rendered, err := harness.RenderSections(ctx, sections, durable.PromptInput{ConversationID: durable.ConversationID(convID), Agent: agent}, harness.NewOrderedMap[string](), func(_ error, section *durable.PromptSection) {
		slog.WarnContext(ctx, "skip CLI prompt section", "section", section.Key)
	})
	if err != nil {
		return cliPromptSections{}, err
	}
	var prompt cliPromptSections
	for _, key := range rendered.Keys() {
		text, _ := rendered.Get(key)
		switch key {
		case "dex-guide":
			prompt.dex = append(prompt.dex, text)
		case "front-desk", "coordinator", "task-delivery", "work-loop", "child-rules":
			prompt.role = append(prompt.role, text)
		case "runner-tools", "memory-rules":
			prompt.session = append(prompt.session, text)
		case "memory", "agent-memory":
			prompt.memory = append(prompt.memory, text)
		}
	}
	return prompt, ctx.Err()
}

type cliMCPGrant struct {
	ctx         context.Context
	server      *mcp.Server
	toolsListed atomic.Bool
	toolsAcked  atomic.Bool
	toolsCalled atomic.Bool
}

func (g *cliMCPGrant) ready() bool {
	return g.toolsCalled.Load() || (g.toolsListed.Load() && g.toolsAcked.Load())
}

// CLIMCP serves only active CLI turns. It stores no bearer tokens or grants on disk.
type CLIMCP struct {
	lifetime        context.Context
	url, executable string
	handler         *mcp.StreamableHTTPHandler
	grants          sync.Map // SHA-256 of the bearer -> cliMCPGrant
}

type cliMCPGrantKey struct{}
type cliMCPStatusKey struct{}
type cliToolWorkdirKey struct{}

// CLIToolWorkdir is the verified Runner location bound to a CLI tool grant.
type CLIToolWorkdir struct {
	RunnerID, Cwd    string
	DefaultWorkspace bool
	Remote           bool
}

// CLIWorkdirForTool returns the location pinned by the grant, if this is a CLI call.
func CLIWorkdirForTool(ctx context.Context) (CLIToolWorkdir, bool) {
	workdir, ok := ctx.Value(cliToolWorkdirKey{}).(CLIToolWorkdir)
	return workdir, ok
}

// NewCLIMCP creates the shared CLI grant handler. The App lifetime bounds every grant.
func NewCLIMCP(lifetime context.Context, endpoint string) (*CLIMCP, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve Dex MCP bridge: %w", err)
	}
	a := &CLIMCP{lifetime: lifetime, url: endpoint, executable: executable}
	a.handler = mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return r.Context().Value(cliMCPGrantKey{}).(*mcp.Server) //nolint:forcetypeassert // ServeHTTP sets the authorized server.
	}, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, MaxRequestBodyBytes: cliproc.CLIMCPMessageLimit,
		// A reverse proxy can keep the public Host on a loopback listener. ServeHTTP checks the grant first.
		DisableLocalhostProtection: true,
	})
	return a, nil
}

// GrantCLIMCP binds the current Bot's tool catalog and Vault snapshot to a claimed turn.
func (b *Bots) GrantCLIMCP(ctx context.Context, a *CLIMCP, input Input, source TaskContext, pin *CLIBinding) (func(), error) {
	if eventExtension(input.Origin) != "" {
		return nil, nil
	}
	if source.ConversationID <= 0 {
		return nil, nil
	}
	if err := b.checkProfile(ctx, Ref{BotID: source.BotID, ID: source.ConversationID}); err != nil {
		return nil, err
	}
	ownerRef, _, _, err := b.dexOARPoolIdentity(ctx, Ref{BotID: source.BotID, ID: source.ConversationID})
	if err != nil {
		return nil, err
	}
	command, endpoint := a.executable, a.url
	if pin.remote != nil {
		info := pin.remote.Info()
		command, endpoint = info.CLIMCPCommand, info.CLIMCPURL
		if command == "" || endpoint == "" {
			return nil, nil
		}
	}
	resource, err := b.toolResources(ctx, source)
	if err != nil {
		return nil, err
	}
	if resource == nil {
		return nil, nil
	}
	extensions := resource.cli.selectExtensions(b.inputExtensionEdit(input, resource.plugins))
	tools := resource.cli.selectTools(extensions)
	if input.TaskDelivery {
		for _, name := range deliveryToolNames {
			if tool, ok := tools[name]; ok {
				tool.direct = true
				tools[name] = tool
			}
		}
	}
	secrets := resource.loaded.Vault
	maps.DeleteFunc(tools, func(name string, tool cliMCPTool) bool {
		return tool.native != nil && secrets.Mask(name) != name
	})
	if len(tools) == 0 {
		return nil, nil
	}
	ctx = context.WithValue(ctx, cliToolWorkdirKey{}, pin.workdir)
	prompt, err := resource.cli.renderPrompt(ctx, extensions, tools, source.ConversationID)
	if err != nil {
		return nil, err
	}
	var existingToken string
	if source.ConversationID != 0 {
		existingToken = b.dexOARBridgeToken(ctx, ownerRef, command, endpoint)
	}
	bridge, revoke := a.grant(ctx, tools, source, secrets, command, endpoint, b.config.DataDir, existingToken)
	if bridge != nil {
		pin.bridge = bridge
		bridge.prompt = prompt
		var index []string
		for _, server := range resource.loaded.serverInfo() {
			if server.State == "connected" {
				index = append(index, fmt.Sprintf("%s (%d tools)", secrets.Mask(server.Name), len(server.Tools)))
			}
		}
		if len(index) > 0 {
			bridge.routing = "\nConnected user MCP servers: " + strings.Join(index, ", ") + ". Search by server name with tool_search."
		}
	}
	return revoke, nil
}

func (a *CLIMCP) grant(ctx context.Context, tools map[string]cliMCPTool, source TaskContext, secrets vault.Snapshot, command, endpoint, dataDir, existingToken string) (*cliBridge, func()) {
	if a.lifetime.Err() != nil {
		return nil, nil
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
	cliMetaTools{tools: tools, source: source, secrets: secrets, dataDir: dataDir}.register(ctx, server)
	token := existingToken
	if token == "" {
		random := make([]byte, 32)
		_, _ = rand.Read(random)
		token = cliproc.CLIMCPTokenPrefix + base64.RawURLEncoding.EncodeToString(random)
	}
	hash := sha256.Sum256([]byte(token))
	grant := &cliMCPGrant{ctx: ctx, server: server}
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if err == nil {
				if rec, ok := ctx.Value(cliMCPStatusKey{}).(*cliMCPStatusWriter); ok {
					switch method {
					case "tools/list":
						rec.toolsListed.Store(true)
					case "tools/call":
						rec.toolsCalled.Store(true)
					}
				}
			}
			return res, err
		}
	})
	a.grants.Store(hash, grant)
	return &cliBridge{command: command, url: endpoint, token: token, used: grant.ready}, func() {
		stop()
		cancel()
		a.grants.CompareAndDelete(hash, grant)
	}
}

type cliMCPStatusWriter struct {
	http.ResponseWriter
	status      int
	writeErr    error
	toolsListed atomic.Bool
	toolsCalled atomic.Bool
}

func (w *cliMCPStatusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *cliMCPStatusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(p)
	if err != nil && w.writeErr == nil {
		w.writeErr = err
	}
	return n, err
}

func (w *cliMCPStatusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (a *CLIMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	var reason string
	var grant *cliMCPGrant
	switch {
	case a.lifetime.Err() != nil:
		reason = "server_stopping"
	case !bearer || token == "":
		reason = "missing_bearer"
	default:
		value, found := a.grants.Load(sha256.Sum256([]byte(token)))
		grant, _ = value.(*cliMCPGrant)
		switch {
		case !found || grant == nil:
			reason = "unknown_or_revoked_token"
		case grant.ctx.Err() != nil:
			reason = "grant_canceled"
		}
	}
	if reason != "" {
		slog.WarnContext(r.Context(), "reject CLI MCP request", "status", http.StatusUnauthorized, "reason", reason)
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "An active CLI turn token is required.", http.StatusUnauthorized)
		return
	}
	if r.Header.Get(cliproc.CLIMCPBridgeAckHeader) == "tools/list" {
		grant.toolsAcked.Store(true)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	rec := &cliMCPStatusWriter{ResponseWriter: w}
	reqCtx := context.WithValue(r.Context(), cliMCPGrantKey{}, grant.server)
	reqCtx = context.WithValue(reqCtx, cliMCPStatusKey{}, rec)
	a.handler.ServeHTTP(rec, r.WithContext(reqCtx))
	if rec.writeErr == nil && rec.status >= http.StatusOK && rec.status < http.StatusMultipleChoices {
		if rec.toolsListed.Load() {
			grant.toolsListed.Store(true)
		}
		if rec.toolsCalled.Load() {
			grant.toolsCalled.Store(true)
		}
	}
}

func (b *Bots) toolResources(ctx context.Context, source TaskContext) (*botResources, error) {
	key, err := b.resourceOwner(ctx, durable.ConversationID(source.ConversationID))
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.resources[key], nil
}
