package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"uuid"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/codemode"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/toolsearch"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/recally-io/dex/internal/vault"
	"github.com/recally-io/dex/internal/vmbudget"
)

func cliToolError(message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: message}}}
}

type cliMetaTools struct {
	tools   map[string]cliMCPTool
	source  func() TaskContext
	secrets vault.Snapshot
	gate    ToolGate
	dataDir string
}

func (a cliMetaTools) register(turnCtx context.Context, server *mcp.Server) {
	add := func(name, description, schema string, readOnly bool, handle func(context.Context, jsontext.Value) (*mcp.CallToolResult, error)) {
		server.AddTool(&mcp.Tool{Name: name, Description: description, InputSchema: jsontext.Value(schema),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly}}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			// The SDK masks HTTP request cancellation for the MCP versions this bridge uses.
			result, err := handle(turnCtx, req.Params.Arguments)
			if err != nil {
				return cliToolError(maskJSONOrText(err.Error(), a.secrets.Mask)), nil
			}
			return result, nil
		})
	}
	add("tool_search", "Search Dex tools and connected MCP tools. Use the exact name in call_tool.",
		`{"type":"object","properties":{"query":{"type":"string","minLength":1},"limit":{"type":"integer","minimum":1,"maximum":25,"default":8}},"required":["query"]}`,
		true, a.search)
	for _, name := range slices.Sorted(maps.Keys(a.tools)) {
		if tool := a.tools[name]; tool.rich != nil {
			definition := tool.definition(name, a.secrets.Mask)
			add(name, definition.Description, string(definition.InputSchema), tool.readOnly, func(ctx context.Context, raw jsontext.Value) (*mcp.CallToolResult, error) {
				return a.execute(ctx, name, raw, false)
			})
		}
	}
	add("call_tool", "Call one tool by its exact name. Use this for Owner approval or image results.",
		`{"type":"object","properties":{"name":{"type":"string","minLength":1},"arguments":{"type":"object","default":{}}},"required":["name"]}`,
		false, a.call)
	add("codemode", "Run JavaScript to call Dex tools. Use await tools[\"name\"](args), Promise.all, and return or text() for output. Use call_tool if a tool needs Owner approval or returns images.",
		`{"type":"object","properties":{"code":{"type":"string"}},"required":["code"]}`,
		false, a.code)
}

func (a cliMetaTools) checkGate(ctx context.Context, source TaskContext, name string, args map[string]any, nested bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.gate == nil {
		return nil
	}
	digest, err := ArgumentsDigest(args)
	if err != nil {
		return err
	}
	block, err := a.gate(ctx, GateCall{Tool: name, Arguments: args, Digest: digest, Nested: nested, botID: source.BotID, executionID: source.ConversationID, secrets: a.secrets,
		context: func(context.Context) (TaskContext, error) { return source, nil }})
	if err != nil {
		return err
	}
	if block != "" {
		return errors.New(block)
	}
	return ctx.Err()
}

func (a cliMetaTools) callSource() TaskContext {
	source := a.source()
	// A previous call must not count as the call that uses the Owner's approval.
	source.Key = source.BotID + "/cli:" + source.SourceRequestID + ":" + uuid.NewV4().String()
	return source
}

var cliSearchTool = toolsearch.CreateTool()

func (a cliMetaTools) search(ctx context.Context, raw jsontext.Value) (*mcp.CallToolResult, error) {
	var input struct {
		Query string         `json:"query"`
		Limit jsontext.Value `json:"limit"`
	}
	if jsonv2.Unmarshal(raw, &input) != nil || strings.TrimSpace(input.Query) == "" {
		return nil, errors.New("tool_search needs a non-empty query and an optional integer limit")
	}
	args := map[string]any{"query": input.Query}
	if len(input.Limit) != 0 {
		var limit int
		if jsonv2.Unmarshal(input.Limit, &limit) != nil || limit < 1 || limit > 25 {
			return nil, errors.New("tool_search limit must be an integer between 1 and 25")
		}
		args["limit"] = limit
	}
	if err := a.checkGate(ctx, a.callSource(), "tool_search", args, false); err != nil {
		return nil, err
	}
	definitions := make(map[string]codemode.Tool, len(a.tools))
	candidates := make([]*durable.ToolRegistration, 0, len(a.tools))
	for _, name := range slices.Sorted(maps.Keys(a.tools)) {
		tool := a.tools[name].definition(name, a.secrets.Mask)
		definitions[name] = tool
		var parameters map[string]any
		if len(tool.InputSchema) != 0 {
			_ = jsonv2.Unmarshal(tool.InputSchema, &parameters)
		}
		candidates = append(candidates, &durable.ToolRegistration{Name: name, Description: tool.Description, Parameters: parameters})
	}
	matches, err := cliSearchTool.Execute(ctx, args, toolSearchCatalog{bot: durable.Agent{Deferred: candidates}})
	if err != nil {
		return nil, err
	}
	result := &mcp.CallToolResult{}
	if matches.Control == nil {
		result.Content = []mcp.Content{&mcp.TextContent{Text: "No matching tools found."}}
		return result, nil
	}
	for _, name := range matches.Control.AddTools {
		entry := a.tools[name]
		tool := definitions[name]
		text := name
		if entry.readOnly {
			text += " [read-only]"
		}
		signature := codemode.RenderToolSignature(tool, codemode.ToolRenderOptions{})
		if strings.Contains(signature, "(args: unknown)") && len(tool.InputSchema) != 0 {
			signature = string(tool.InputSchema)
		}
		text += "\n" + tool.Description + "\n" + signature
		if codemode.ToCodemodeIdentifier(name) != name {
			text += fmt.Sprintf("\nUse tools[%q] in codemode.", name)
		}
		result.Content = append(result.Content, &mcp.TextContent{Text: text})
	}
	return result, nil
}

func (t cliMCPTool) description() string {
	if t.native != nil {
		return t.native.Description
	}
	return t.tool.description
}

func (t cliMCPTool) definition(name string, mask func(string) string) codemode.Tool {
	parameters := t.tool.schema
	if t.native != nil {
		parameters = t.native.Parameters
	}
	raw, _ := jsonv2.Marshal(parameters)
	masked := jsontext.Value(maskJSONOrText(string(raw), mask))
	if masked.Compact() != nil {
		masked = nil
	}
	return codemode.Tool{Name: name, Description: maskJSONOrText(t.description(), mask), InputSchema: masked}
}

func (a cliMetaTools) call(ctx context.Context, raw jsontext.Value) (*mcp.CallToolResult, error) {
	var input struct {
		Name      string         `json:"name"`
		Arguments jsontext.Value `json:"arguments"`
	}
	if jsonv2.Unmarshal(raw, &input) != nil || input.Name == "" {
		return nil, errors.New("call_tool needs an exact tool name; use tool_search to find one")
	}
	return a.execute(ctx, input.Name, input.Arguments, false)
}

func (a cliMetaTools) execute(ctx context.Context, name string, raw jsontext.Value, nested bool) (*mcp.CallToolResult, error) {
	tool, ok := a.tools[name]
	if !ok {
		return nil, errors.New("unknown tool; use tool_search to find its exact name")
	}
	args := make(map[string]any)
	if len(raw) != 0 && (raw.Kind() != jsontext.KindBeginObject || jsonv2.Unmarshal(raw, &args) != nil) {
		return nil, errors.New("tool arguments must be a JSON object")
	}
	source := a.callSource()
	if tool.rich != nil {
		if valid, err := tool.validator.Check(args); err != nil || !valid {
			return nil, errors.New("tool arguments do not match the tool schema")
		}
		if err := a.checkGate(ctx, source, name, args, nested); err != nil {
			return nil, err
		}
		result, err := tool.rich(ctx, args)
		if err != nil {
			return nil, err
		}
		return a.toolResult(result), nil
	}
	if tool.native == nil {
		if valid, err := tool.validator.Check(args); err != nil || !valid {
			return nil, errors.New("tool arguments do not match the tool schema")
		}
		invoke, err := tool.tool.decode(args)
		if err != nil {
			return nil, err
		}
		if err := a.checkGate(ctx, source, name, args, nested); err != nil {
			return nil, err
		}
		text, err := invoke(ctx, source)
		if err != nil {
			return nil, err
		}
		if tool.tool.jsonResult {
			text, err = maskJSONTokens(text, a.secrets.Mask, false)
			if err != nil || !jsontext.Value(text).IsValid() {
				return cliToolError("Could not mask the JSON tool result."), nil //nolint:nilerr // The masking error may contain part of the result.
			}
		} else {
			text = maskJSONOrText(text, a.secrets.Mask)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
	}
	if err := a.checkGate(ctx, source, name, args, nested); err != nil {
		return nil, err
	}
	result, err := tool.native.Execute(ctx, args, nil)
	if err != nil {
		return nil, err
	}
	return a.toolResult(result), nil
}

// toolResult converts a native result to MCP content with masked text and images.
func (a cliMetaTools) toolResult(result durable.ToolExecutionResult) *mcp.CallToolResult {
	out := &mcp.CallToolResult{IsError: isToolError(result), Content: []mcp.Content{}}
	for _, block := range result.Output {
		switch block := block.(type) {
		case ai.TextContent:
			out.Content = append(out.Content, &mcp.TextContent{Text: maskJSONOrText(block.Text, a.secrets.Mask)})
		case ai.ImageContent:
			if image := a.maskedImage(block.Data, block.MimeType); image != nil {
				out.Content = append(out.Content, image)
			}
		}
	}
	for _, note := range result.Diagnostics {
		out.Content = append(out.Content, &mcp.TextContent{Text: maskJSONOrText(note.Message, a.secrets.Mask)})
	}
	return out
}

func (a cliMetaTools) maskedImage(data, mimeType string) *mcp.ImageContent {
	if a.secrets.Mask(data) != data || a.secrets.Mask(mimeType) != mimeType {
		return nil
	}
	decoded, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil
	}
	return &mcp.ImageContent{Data: decoded, MIMEType: mimeType}
}

func (a cliMetaTools) code(ctx context.Context, raw jsontext.Value) (*mcp.CallToolResult, error) {
	var input struct {
		Code *string `json:"code"`
	}
	if jsonv2.Unmarshal(raw, &input) != nil || input.Code == nil {
		return nil, errors.New("codemode needs a code string")
	}
	if err := a.checkGate(ctx, a.callSource(), "codemode", map[string]any{"code": *input.Code}, false); err != nil {
		return nil, err
	}
	parsed, err := codemode.ParseCodemodeSource(*input.Code)
	if err != nil {
		return nil, err
	}
	timeout := int64(60_000)
	if parsed.Options.TimeoutMs != nil {
		timeout = min(*parsed.Options.TimeoutMs, 600_000)
	}

	opts := vmbudget.Options(a.dataDir)
	names := slices.Sorted(maps.Keys(a.tools))
	// Exact names must claim their slots before a different name can add an alias.
	for _, exact := range []bool{true, false} {
		for _, name := range names {
			if (codemode.ToCodemodeIdentifier(name) == name) == exact {
				opts.Tools = append(opts.Tools, codemode.Tool{
					Name: name, Description: maskJSONOrText(a.tools[name].description(), a.secrets.Mask),
					Execute: func(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
						return a.codeCall(ctx, name, args)
					},
				})
			}
		}
	}
	sb, err := codemode.NewSandbox(opts)
	if err != nil {
		if errors.Is(err, vmbudget.ErrFull) || errors.Is(err, vmbudget.ErrUnavailable) {
			return nil, fmt.Errorf("%w. Use call_tool instead", err)
		}
		return nil, err
	}
	defer func() { _ = sb.Close() }()
	res, err := sb.Execute(ctx, parsed.Code, codemode.ExecuteOptions{TimeoutMs: float64(timeout)})
	if err != nil {
		return nil, err
	}
	out := &mcp.CallToolResult{IsError: !res.OK, Content: []mcp.Content{}}
	for _, item := range res.Output {
		switch item.Type {
		case codemode.OutputItemText:
			out.Content = append(out.Content, &mcp.TextContent{Text: maskJSONOrText(item.Text, a.secrets.Mask)})
		case codemode.OutputItemImage:
			if image := a.maskedImage(item.Data, item.MimeType); image != nil {
				out.Content = append(out.Content, image)
			}
		}
	}
	if res.Value != nil {
		out.Content = append(out.Content, &mcp.TextContent{Text: maskJSONOrText(string(res.Value), a.secrets.Mask)})
	}
	if res.Error != nil {
		message := res.Error.Message
		if res.Error.Kind == codemode.ErrorSandbox && (message == vmbudget.ErrFull.Error() || message == vmbudget.ErrUnavailable.Error()) {
			message += ". Use call_tool instead."
		}
		out.Content = append(out.Content, &mcp.TextContent{Text: maskJSONOrText(message, a.secrets.Mask)})
	}
	return out, nil
}

func (a cliMetaTools) codeCall(ctx context.Context, name string, raw json.RawMessage) (json.RawMessage, error) {
	result, err := a.execute(ctx, name, raw, true)
	if err != nil {
		return nil, errors.New(maskJSONOrText(err.Error(), a.secrets.Mask))
	}
	var texts []string
	for _, block := range result.Content {
		switch block := block.(type) {
		case *mcp.TextContent:
			texts = append(texts, block.Text)
		case *mcp.ImageContent:
			texts = append(texts, "[image omitted in codemode; use call_tool for images]")
		}
	}
	if result.IsError {
		if len(texts) == 0 {
			return nil, errors.New("tool call failed")
		}
		return nil, errors.New(strings.Join(texts, "\n"))
	}
	values := make([]any, 0, len(texts))
	for _, text := range texts {
		if value := jsontext.Value(text); value.IsValid() {
			values = append(values, value)
		} else {
			values = append(values, text)
		}
	}
	if len(values) == 1 {
		return jsonv2.Marshal(values[0])
	}
	return jsonv2.Marshal(values)
}
