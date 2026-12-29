package ai

import (
	"cmp"
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func OpenAICompletionsAPI() ModelsStreamFunction {
	return relayAPI(types.RelayFormatOpenAI)
}
func OpenAIResponsesAPI() ModelsStreamFunction {
	return relayAPI(types.RelayFormatOpenAIResponses)
}
func AnthropicMessagesAPI() ModelsStreamFunction { return relayAPI(types.RelayFormatClaude) }

func relayAPI(format types.RelayFormat) ModelsStreamFunction {
	stream := func(ctx context.Context, model *Model, t TranscriptContext, o StreamOptions) (*AssistantMessageEventStream, error) {
		baseURL, provider, key := "https://api.openai.com/v1", "openai", "Authorization"
		headers := map[string]string{}
		token := "Bearer " + o.APIKey
		if format == types.RelayFormatClaude {
			baseURL, provider, key = "https://api.anthropic.com/v1", "anthropic", "x-api-key"
			headers["anthropic-version"] = "2023-06-01"
			token = o.APIKey
		}
		key = cmp.Or(model.ProviderMeta.AuthHeader, key)
		wireID := model.ID
		if key == "cf-aig-authorization" {
			token = "Bearer " + o.APIKey
			// Preserve the registered ID for lookups. Passthroughs take the upstream ID.
			switch model.ProviderMeta.API {
			case APIAnthropicMessages:
				wireID = strings.ReplaceAll(strings.TrimPrefix(model.ID, "anthropic/"), ".", "-")
			case APIOpenAIResponses:
				wireID = strings.TrimPrefix(model.ID, "openai/")
			case APIOpenAICompletions, APIAzureOpenAI, APIBedrockConverseStream, APIGoogleGenerativeAI:
				// Keep the registered ID.
			}
		}
		if model.ProviderMeta.API == APIAzureOpenAI {
			key, token = "api-key", o.APIKey
		}
		if o.APIKey != "" && o.APIKey != "none" {
			headers[key] = token
		}
		base, err := resolveEndpointBaseURL(model, o, baseURL, provider)
		if err != nil {
			return nil, err
		}
		if format == types.RelayFormatClaude && strings.TrimRight(base, "/") == "https://api.anthropic.com" {
			base = baseURL
		}
		var endpoint string
		switch format {
		case types.RelayFormatOpenAI:
			endpoint, err = url.JoinPath(base, "chat/completions")
			if model.ProviderMeta.API == APIAzureOpenAI {
				endpoint, err = url.JoinPath(base, "openai/deployments", url.PathEscape(model.ProviderMeta.Deployment), "chat/completions")
				if err == nil {
					endpoint += "?" + url.Values{"api-version": {model.ProviderMeta.APIVersion}}.Encode()
				}
			}
		case types.RelayFormatOpenAIResponses:
			endpoint, err = url.JoinPath(base, "responses")
		case types.RelayFormatClaude:
			endpoint, err = url.JoinPath(base, "messages")
		default:
			return nil, fmt.Errorf("unsupported relay format %q", format)
		}
		if err != nil {
			return nil, err
		}
		meta := &convmeta.Values{
			OriginModelName: wireID, UpstreamModelName: wireID, ChannelMetaAttached: true, IsStream: !o.complete,
			Options: &convmeta.Options{
				ToolLossPolicy: types.ConversionLossPolicySafe,
				Claude:         convmeta.ClaudeOptions{DefaultMaxTokens: func(string) int { return cmp.Or(model.Capabilities.MaxOutputTokens, 4096) }},
			},
		}
		converted, err := relayRequest(ctx, meta, format, model, t, o, endpoint)
		if err != nil {
			return nil, fmt.Errorf("relay request: %w", err)
		}
		accept := "text/event-stream"
		if o.complete {
			accept = "application/json"
		}
		// RelayKit uses omitempty on an interface. Claude requires input even for a tool with no arguments.
		request, err := providerRequest(ctx, model, o, endpoint, accept, converted.Value, headers, jsonv1.OmitEmptyWithLegacySemantics(format == types.RelayFormatClaude))
		if err != nil {
			return nil, err
		}
		return consumeProvider(ctx, model, o, request, func(reader io.Reader, w *streamWriter) error {
			w.diagnostics(converted.Diagnostics)
			return w.readRelay(ctx, meta, format, reader, model)
		}), nil
	}
	return stream
}

// Responses input keeps call IDs and multimodal tool results together.
func relayRequest(ctx context.Context, meta *convmeta.Values, format types.RelayFormat, model *Model, t TranscriptContext, o StreamOptions, endpoint string) (*relayconvert.RequestResult, error) {
	var losses []types.ConversionDiagnostic
	omitted := func(path string) {
		losses = append(losses, types.ConversionDiagnostic{Code: "transcript_field_omitted", Path: path, Message: "Responses input cannot represent this transcript field", Severity: types.ConversionDiagnosticWarning, From: "harness", To: types.RelayFormatOpenAIResponses})
	}
	source := dto.OpenAIResponsesRequest{Model: meta.UpstreamModelName, Stream: new(meta.IsStream)}
	if format == types.RelayFormatOpenAIResponses {
		source.Store = []byte("false")
	}
	if model.ProviderMeta.API != APIOpenAICompletions && model.ProviderMeta.Reasoning {
		requested := string(o.Thinking)
		if requested == "" || requested == string(ThinkingOff) {
			if mapped, ok := resolveMappedThinking(model, ThinkingLevel(ThinkingOff)); ok {
				source.Reasoning = &dto.Reasoning{Effort: mapped}
			}
		} else if mapped, ok := resolveMappedThinking(model, ThinkingLevel(requested)); ok {
			source.Reasoning = &dto.Reasoning{Effort: mapped, Summary: "auto"}
		}
	}

	// Responses input cannot represent per-turn reasoning or tool-bearing system messages.
	if format == types.RelayFormatOpenAI {
		body, err := completionPayload(&source, model, t, o, endpoint)
		if err != nil {
			return nil, err
		}
		for _, message := range t.messages {
			if tool, ok := message.(ToolResultMessage); ok && tool.IsError {
				omitted("isError")
			}
		}
		return &relayconvert.RequestResult{Value: body, Diagnostics: losses}, nil
	}
	input := make([]any, 0, len(t.messages))
	var tools []any
	// RelayKit can merge a text answer and its calls. Anchor each signature to
	// the following block, not to an index in the converted message list.
	type anchor struct {
		kind, value string
		thoughts    []dto.ClaudeMediaMessage
	}
	signed := map[int]anchor{}
	assistantBlocks := 0
	failed := map[string]bool{}
	var err error
	if system := GetCurrentSystemMessage(t.messages); system != nil {
		if text := GetSystemMessageText(*system); text != "" {
			source.Instructions, err = json.Marshal(text)
			if err != nil {
				return nil, err
			}
		}
		for _, tool := range system.ToolsAdded {
			declaration := JSONObject{"type": "function", "name": tool.Name, "description": tool.Description, "parameters": tool.Parameters}
			tools = append(tools, declaration)
		}
	}
	for _, message := range t.messages {
		switch message := message.(type) {
		case UserMessage:
			var content any
			switch user := message.Content.(type) {
			case UserText:
				content = string(user)
			case UserContentBlocks:
				content = responseUserBlocks(user)
			}
			input = append(input, JSONObject{"role": "user", "content": content})
		case AssistantMessage:
			var thoughts []dto.ClaudeMediaMessage
			for _, block := range message.Content {
				switch block := block.(type) {
				case TextContent:
					if len(thoughts) > 0 {
						signed[assistantBlocks] = anchor{"text", block.Text, thoughts}
						thoughts = nil
					}
					assistantBlocks++
					input = append(input, JSONObject{"role": "assistant", "content": block.Text})
				case ThinkingContent:
					if !message.fromModel(model) {
						continue
					}
					if block.Redacted {
						return nil, fmt.Errorf("cannot replay redacted thinking")
					}
					if block.ThinkingSignature != "" {
						if format != types.RelayFormatClaude {
							return nil, fmt.Errorf("signed thinking requires Claude Messages")
						}
						thoughts = append(thoughts, dto.ClaudeMediaMessage{Type: "thinking", Thinking: &block.Thinking, Signature: block.ThinkingSignature})
					}
				case ToolCall:
					if len(thoughts) > 0 {
						signed[assistantBlocks] = anchor{"tool_use", block.ID, thoughts}
						thoughts = nil
					}
					assistantBlocks++
					raw, err := json.Marshal(block.Arguments)
					if err != nil {
						return nil, err
					}
					input = append(input, JSONObject{"type": "function_call", "call_id": block.ID, "name": block.Name, "arguments": string(raw)})
				}
			}
			if len(thoughts) > 0 {
				return nil, fmt.Errorf("cannot attach signed thinking without a following text or tool block")
			}
		case ToolResultMessage:
			if message.IsError && format == types.RelayFormatClaude {
				failed[message.ToolCallID] = true
			} else if message.IsError {
				omitted("isError")
			}
			var output any = ContentText(message.Content)
			for _, block := range message.Content {
				if _, isImage := block.(ImageContent); isImage {
					output = responseUserBlocks(message.Content)
					break
				}
			}
			input = append(input, JSONObject{"type": "function_call_output", "call_id": message.ToolCallID, "output": output})
		}
	}
	source.Input, err = json.Marshal(input)
	if err != nil {
		return nil, err
	}
	if len(tools) > 0 {
		source.Tools, err = json.Marshal(tools, json.Deterministic(true))
		if err != nil {
			return nil, err
		}
	}
	if o.MaxTokens > 0 {
		source.MaxOutputTokens = new(uint(o.MaxTokens))
	}

	if format == types.RelayFormatClaude && source.Reasoning != nil {
		limit := cmp.Or(o.MaxTokens, model.Capabilities.MaxOutputTokens, 4096)
		budget, adjusted := anthropicThinkingBudget(ThinkingLevel(source.Reasoning.Effort), limit)
		if adjusted != limit {
			source.MaxOutputTokens = new(uint(adjusted))
		}
		if budget > 0 {
			meta.ReasoningConversion = &dto.ReasoningConversionState{Mode: "enabled", BudgetTokens: &budget}
		}
	}
	result, err := relayconvert.ConvertRequest(ctx, meta, format, &source)
	if err != nil {
		return nil, err
	}
	// Restore fields that have no representation in the intermediate Responses DTO.
	if len(signed)+len(failed) > 0 {
		req, ok := result.Value.(*dto.ClaudeRequest)
		if !ok {
			return nil, fmt.Errorf("unexpected Claude request %T", result.Value)
		}
		pos := 0
		for i := range req.Messages {
			m := &req.Messages[i]
			if m.IsStringContent() {
				continue
			}
			blocks, err := m.ParseContent()
			if err != nil {
				return nil, err
			}
			var restored []dto.ClaudeMediaMessage
			for _, b := range blocks {
				if m.Role == "assistant" {
					if want, ok := signed[pos]; ok {
						if b.Type != want.kind || (b.Type == "tool_use" && b.Id != want.value) || (b.Type == "text" && (b.Text == nil || *b.Text != want.value)) {
							return nil, fmt.Errorf("claude conversion changed signed block order")
						}
						restored = append(restored, want.thoughts...)
						delete(signed, pos)
					}
					pos++
				}
				if b.Type == "tool_result" && failed[b.ToolUseId] {
					b.IsError = new(true)
					delete(failed, b.ToolUseId)
				}
				restored = append(restored, b)
			}
			m.Content = restored
		}
		if len(signed)+len(failed) > 0 {
			return nil, fmt.Errorf("claude conversion lost tool references")
		}
	}
	result.Diagnostics = append(result.Diagnostics, losses...)
	return result, nil
}
func responseUserBlocks(content UserContentBlocks) []any {
	blocks := make([]any, 0, len(content))
	for _, item := range content {
		switch item := item.(type) {
		case TextContent:
			blocks = append(blocks, JSONObject{"type": "input_text", "text": item.Text})
		case ImageContent:
			blocks = append(blocks, JSONObject{"type": "input_image", "image_url": "data:" + item.MimeType + ";base64," + item.Data})
		}
	}
	return blocks
}

// The host accepts inline images only. Never retrieve a URL from a transcript.
func init() {
	relayconvert.SetMediaResolver(relayconvert.MediaResolver{GetBase64Data: func(ctx context.Context, source types.FileSource, _ ...string) (string, string, error) {
		if source.IsURL() {
			return "", "", fmt.Errorf("remote media is disabled")
		}
		raw := source.GetRawData()
		if mime, data, ok := strings.Cut(raw, ";base64,"); ok && strings.HasPrefix(mime, "data:image/") {
			return data, strings.TrimPrefix(mime, "data:"), ctx.Err()
		}
		if b, ok := source.(*types.Base64Source); ok && strings.HasPrefix(b.MimeType, "image/") {
			return raw, b.MimeType, ctx.Err()
		}
		return "", "", fmt.Errorf("expected an inline image")
	}})
}
