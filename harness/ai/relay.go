package ai

import (
	"cmp"
	"context"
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

func OpenAICompletionsAPI() *ProviderStreams {
	return relayAPI(types.RelayFormatOpenAI)
}
func OpenAIResponsesAPI() *ProviderStreams {
	return relayAPI(types.RelayFormatOpenAIResponses)
}
func AnthropicMessagesAPI() *ProviderStreams { return relayAPI(types.RelayFormatClaude) }

func relayAPI(format types.RelayFormat) *ProviderStreams {
	stream := func(ctx context.Context, model *Model, t TranscriptContext, o StreamOptions) (*AssistantMessageEventStream, error) {
		baseURL, provider, key := "https://api.openai.com/v1", "openai", "Authorization"
		headers := map[string]string{}
		token := "Bearer " + o.APIKey
		if format == types.RelayFormatClaude {
			baseURL, provider, key = "https://api.anthropic.com/v1", "anthropic", "x-api-key"
			headers["anthropic-version"] = "2023-06-01"
			token = o.APIKey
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
			OriginModelName: model.ID, UpstreamModelName: model.ID, ChannelMetaAttached: true, IsStream: !o.complete,
			Options: &convmeta.Options{
				ToolLossPolicy: types.ConversionLossPolicySafe,
				Claude:         convmeta.ClaudeOptions{DefaultMaxTokens: func(string) int { return cmp.Or(model.Capabilities.MaxOutputTokens, 4096) }},
			},
		}
		converted, err := relayRequest(ctx, meta, format, model, t, o)
		if err != nil {
			return nil, fmt.Errorf("relay request: %w", err)
		}
		accept := "text/event-stream"
		if o.complete {
			accept = "application/json"
		}
		request, err := providerRequest(ctx, model, o, endpoint, accept, converted.Value, headers)
		if err != nil {
			return nil, err
		}
		return consumeProvider(ctx, model, o, request, func(reader io.Reader, w *streamWriter) error {
			w.diagnostics(converted.Diagnostics)
			return w.readRelay(ctx, meta, format, reader, model, o)
		}), nil
	}
	return &ProviderStreams{Stream: stream, StreamSimple: stream}
}

// Responses input keeps call IDs and multimodal tool results together.
func relayRequest(ctx context.Context, meta *convmeta.Values, format types.RelayFormat, model *Model, t TranscriptContext, o StreamOptions) (*relayconvert.RequestResult, error) {
	input := make([]any, 0, len(t.messages))
	var tools []any
	var losses []types.ConversionDiagnostic
	omitted := func(path string) {
		losses = append(losses, types.ConversionDiagnostic{Code: "transcript_field_omitted", Path: path, Message: "Responses input cannot represent this transcript field", Severity: types.ConversionDiagnosticWarning, From: "harness", To: types.RelayFormatOpenAIResponses})
	}
	source := dto.OpenAIResponsesRequest{Model: model.ID, Stream: new(meta.IsStream)}
	if format == types.RelayFormatOpenAIResponses {
		source.Store = []byte("false")
	}
	var err error
	if system := GetCurrentSystemMessage(t.messages); system != nil {
		if text := GetSystemMessageText(*system); text != "" {
			source.Instructions, err = json.Marshal(text)
			if err != nil {
				return nil, err
			}
		}
		for _, tool := range system.ToolsAdded {
			tools = append(tools, JSONObject{"type": "function", "name": tool.Name, "description": tool.Description, "parameters": tool.Parameters})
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
			for _, block := range message.Content {
				switch block := block.(type) {
				case TextContent:
					input = append(input, JSONObject{"role": "assistant", "content": block.Text})
				case ThinkingContent:
					if block.ThinkingSignature != "" {
						omitted("thinkingSignature")
					}
				case ToolCall:
					raw, err := json.Marshal(block.Arguments)
					if err != nil {
						return nil, err
					}
					input = append(input, JSONObject{"type": "function_call", "call_id": block.ID, "name": block.Name, "arguments": string(raw)})
				}
			}
		case ToolResultMessage:
			if message.IsError {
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
		source.Tools, err = json.Marshal(tools)
		if err != nil {
			return nil, err
		}
	}
	if o.MaxTokens > 0 {
		source.MaxOutputTokens = new(uint(o.MaxTokens))
	}
	if o.TemperatureSet {
		source.Temperature = &o.Temperature
	}
	if o.ToolChoice != nil {
		source.ToolChoice, err = json.Marshal(o.ToolChoice)
		if err != nil {
			return nil, err
		}
	}
	if model.ProviderMeta.Reasoning {
		requested := cmp.Or(o.ReasoningEffort, string(o.Thinking))
		if requested == "" || requested == string(ThinkingOff) {
			if mapped, ok := resolveMappedThinking(model, ThinkingLevel(ThinkingOff)); ok {
				source.Reasoning = &dto.Reasoning{Effort: mapped}
			}
		} else if mapped, ok := resolveMappedThinking(model, ThinkingLevel(requested)); ok {
			source.Reasoning = &dto.Reasoning{Effort: mapped, Summary: cmp.Or(o.ReasoningSummary, "auto")}
		}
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
	if chat, ok := result.Value.(*dto.GeneralOpenAIRequest); ok {
		compat := model.ProviderMeta.Compat
		if compat != nil {
			if compat.MaxTokensField == "max_tokens" {
				chat.MaxTokens, chat.MaxCompletionTokens = chat.MaxCompletionTokens, nil
			}
			if compat.SupportsReasoningEffort != nil && !*compat.SupportsReasoningEffort {
				chat.ReasoningEffort = ""
			}
		}
		if meta.IsStream && (compat == nil || compat.SupportsUsageInStreaming == nil || *compat.SupportsUsageInStreaming) {
			chat.StreamOptions = &dto.StreamOptions{IncludeUsage: true}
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
