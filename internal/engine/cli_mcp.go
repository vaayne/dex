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
func (a CLITools) exposeRich(native *durable.ToolRegistration, tool ContextJSONTool, readOnly bool, rich func(context.Context, map[string]any) (durable.ToolExecutionResult, error)) {
	if a.tools != nil {
		a.tools[native] = cliMCPTool{tool: tool, readOnly: readOnly, direct: true, rich: func(ctx context.Context, _ TaskContext, args map[string]any) (durable.ToolExecutionResult, error) {
			return rich(ctx, args)
		}}
	}
}

func (a CLITools) exposeAccountDirect(native *durable.ToolRegistration, tool ContextJSONTool, readOnly bool, rich func(context.Context, TaskContext, map[string]any) (durable.ToolExecutionResult, error)) {
	if a.tools != nil {
		a.tools[native] = cliMCPTool{tool: tool, readOnly: readOnly, direct: true, rich: rich}
	}
}

// RegisterContext binds the same context-aware handler to native and CLI calls.
func (a CLITools) RegisterContext(botID string, registration *durable.ToolRegistration, readOnly bool, invoke func(context.Context, TaskContext, map[string]any) (durable.ToolExecutionResult, error)) {
	registration.Execute = func(ctx context.Context, raw any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
		args, err := durable.FromJSONValue[map[string]any](raw)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		source, err := accountToolContext(ctx, api, botID, false)
		if errors.Is(err, errChatGrant) {
			source, err = sourceContext(ctx, api, botID)
		}
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		return invoke(ctx, source, args)
	}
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
type cliFileToolAPI struct{ memoryToolAPI }

func (cliFileToolAPI) Agent(context.Context) (durable.Agent, error) {
	return durable.Agent{}, errors.New("CLI file tools cannot read images; use a UTF-8 text file")
}

// Check the opened file before PiG decodes it with replacement characters.
// Use the same reader so this check and the read see the same file.
func (e confinedFileEnv) OpenBinaryReader(ctx context.Context, path string, opts *durableenv.OpenBinaryReaderOptions) (durableenv.BinaryReader, error) {
	reader, err := e.ExecutionEnv.OpenBinaryReader(ctx, path, opts)
	if _, cli := CLIProjectForTool(ctx); err != nil || !cli {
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
	return NewContextTextTool(native.Name, native.Description, native.Parameters, true, func(ctx context.Context, _ TaskContext, args map[string]any) (string, error) {
		var env durableenv.ExecutionEnv
		if envFor != nil {
			var err error
			env, err = envFor(ctx)
			if err != nil {
				return "", err
			}
		}
		result, err := native.Execute(ctx, args, cliFileToolAPI{memoryToolAPI{env: env}})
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
		case "front-desk", "work-loop", "child-rules":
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
	ctx    context.Context
	server *mcp.Server
	scope  *AccountCLITurn
}

// CLIMCP serves only active CLI turns. It stores no bearer tokens or grants on disk.
type CLIMCP struct {
	lifetime        context.Context
	url, executable string
	handler         *mcp.StreamableHTTPHandler
	grants          sync.Map // SHA-256 of the bearer -> cliMCPGrant
}

type cliMCPGrantKey struct{}
type cliToolProjectKey struct{}

// CLIToolProject is the verified Runner location bound to a CLI tool grant.
type CLIToolProject struct {
	RunnerID, Cwd    string
	DefaultWorkspace bool
	Remote           bool
}

// CLIProjectForTool returns the location pinned by the grant, if this is a CLI call.
func CLIProjectForTool(ctx context.Context) (CLIToolProject, bool) {
	project, ok := ctx.Value(cliToolProjectKey{}).(CLIToolProject)
	return project, ok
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
	command, endpoint := a.executable, a.url
	if pin.remote != nil {
		info := pin.remote.Info()
		command, endpoint = info.CLIMCPCommand, info.CLIMCPURL
		if command == "" || endpoint == "" {
			return nil, nil
		}
	}
	b.mu.Lock()
	resource := b.resources[source.BotID]
	b.mu.Unlock()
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
	ctx = context.WithValue(ctx, cliToolProjectKey{}, pin.project)
	prompt, err := resource.cli.renderPrompt(ctx, extensions, tools, source.ConversationID)
	if err != nil {
		return nil, err
	}
	var existingToken string
	if source.ConversationID != 0 {
		existingToken = b.dexOARBridgeToken(Ref{BotID: source.BotID, ID: source.ConversationID}, command, endpoint)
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
	return a.grantScoped(ctx, tools, source, secrets, command, endpoint, dataDir, existingToken, nil)
}

func (a *CLIMCP) grantScoped(ctx context.Context, tools map[string]cliMCPTool, source TaskContext, secrets vault.Snapshot, command, endpoint, dataDir, existingToken string, scope *AccountCLITurn) (*cliBridge, func()) {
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
	meta := cliMetaTools{tools: tools, source: source, secrets: secrets, dataDir: dataDir}
	if scope != nil {
		meta.authorize = func(ctx context.Context) error {
			if !scope.Dispatched() {
				return ErrInvalidInput
			}
			return scope.Authorize(ctx)
		}
	}
	meta.register(ctx, server)
	token := existingToken
	if token == "" {
		random := make([]byte, 32)
		_, _ = rand.Read(random)
		token = cliproc.CLIMCPTokenPrefix + base64.RawURLEncoding.EncodeToString(random)
	}
	hash := sha256.Sum256([]byte(token))
	grant := &cliMCPGrant{ctx: ctx, server: server, scope: scope}
	a.grants.Store(hash, grant)
	return &cliBridge{command: command, url: endpoint, token: token}, func() {
		stop()
		cancel()
		a.grants.CompareAndDelete(hash, grant)
	}
}

func (a *CLIMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.serve(w, r, false, "")
}

// ServeAccount checks the turn and any browser identity that accompanied it.
func (a *CLIMCP) ServeAccount(w http.ResponseWriter, r *http.Request, user string) {
	a.serve(w, r, true, user)
}

func (a *CLIMCP) serve(w http.ResponseWriter, r *http.Request, account bool, user string) {
	w.Header().Set("Cache-Control", "no-store")
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	value, found := a.grants.Load(sha256.Sum256([]byte(token)))
	grant, _ := value.(*cliMCPGrant)
	if !bearer || !found || grant == nil || grant.ctx.Err() != nil || a.lifetime.Err() != nil {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "An active CLI turn token is required.", http.StatusUnauthorized)
		return
	}

	if account && (grant.scope == nil || !grant.scope.allows(r.Context(), user, r.PathValue("id"))) ||
		!account && grant.scope != nil {
		http.Error(w, "The CLI turn is not available.", http.StatusForbidden)
		return
	}
	a.handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), cliMCPGrantKey{}, grant.server)))
}
