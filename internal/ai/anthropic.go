package ai

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/url"
	"strings"
)

func AnthropicMessagesAPI() *ProviderStreams {
	return &ProviderStreams{Stream: streamAnthropic, StreamSimple: streamAnthropic}
}

func streamAnthropic(ctx context.Context, model *Model, t TranscriptContext, o StreamOptions) (*AssistantMessageEventStream, error) {
	var messages, tools []any
	maxTokens := cmp.Or(o.MaxTokens, model.Capabilities.MaxOutputTokens, 4096)
	payload := JSONObject{"model": model.ID, "stream": true, "max_tokens": maxTokens}
	if model.ProviderMeta.Reasoning && o.Thinking != "" && o.Thinking != ThinkingLevel(ThinkingOff) {
		if mapped, ok := resolveMappedThinking(model, o.Thinking); ok {
			budget, adjustedMax := anthropicThinkingBudget(ThinkingLevel(mapped), maxTokens)
			if budget > 0 {
				payload["max_tokens"] = adjustedMax
				payload["thinking"] = JSONObject{"type": "enabled", "budget_tokens": budget}
			}
		}
	}
	if system := GetCurrentSystemMessage(t.messages); system != nil {
		if text := GetSystemMessageText(*system); text != "" {
			payload["system"] = text
		}
		for _, tool := range system.ToolsAdded {
			tools = append(tools, JSONObject{"name": tool.Name, "description": tool.Description, "input_schema": tool.Parameters})
		}
	}
	if len(tools) > 0 {
		payload["tools"] = tools
	}
	if o.TemperatureSet {
		payload["temperature"] = o.Temperature
	}
	if o.ToolChoice != nil {
		payload["tool_choice"] = o.ToolChoice
	}
	for _, message := range t.messages {
		switch message := message.(type) {
		case UserMessage:
			var content []any
			switch user := message.Content.(type) {
			case UserText:
				content = []any{JSONObject{"type": "text", "text": string(user)}}
			case UserContentBlocks:
				content = anthropicUserBlocks(user)
			}
			messages = appendAnthropic(messages, "user", content)
		case AssistantMessage:
			var content []any
			for _, block := range message.Content {
				switch block := block.(type) {
				case TextContent:
					if block.Text != "" {
						content = append(content, JSONObject{"type": "text", "text": block.Text})
					}
				case ThinkingContent:
					if block.ThinkingSignature != "" {
						content = append(content, JSONObject{"type": "thinking", "thinking": block.Thinking, "signature": block.ThinkingSignature})
					}
				case ToolCall:
					content = append(content, JSONObject{"type": "tool_use", "id": block.ID, "name": block.Name, "input": block.Arguments})
				}
			}
			messages = appendAnthropic(messages, "assistant", content)
		case ToolResultMessage:
			result := JSONObject{"type": "tool_result", "tool_use_id": message.ToolCallID, "content": anthropicUserBlocks(message.Content), "is_error": message.IsError}
			messages = appendAnthropic(messages, "user", []any{result})
		}
	}
	payload["messages"] = messages
	base, err := resolveEndpointBaseURL(model, o, "https://api.anthropic.com/v1", "anthropic")
	if err != nil {
		return nil, err
	}
	if strings.TrimRight(base, "/") == "https://api.anthropic.com" {
		base += "/v1"
	}
	endpoint, err := url.JoinPath(base, "messages")
	if err != nil {
		return nil, err
	}
	headers := map[string]string{"anthropic-version": "2023-06-01"}
	if o.APIKey != "" && o.APIKey != "none" {
		headers["x-api-key"] = o.APIKey
	}
	request, err := providerRequest(ctx, model, o, endpoint, "text/event-stream", payload, headers)
	if err != nil {
		return nil, err
	}
	return consumeProvider(ctx, model, o, request, func(reader io.Reader, w *streamWriter) error {
		return readAnthropic(ctx, model, o, reader, w)
	}), nil
}
func anthropicThinkingBudget(level ThinkingLevel, maxTokens int) (budget int, adjustedMax int) {
	switch level {
	case ThinkingLevelMinimal:
		budget = 1024
	case ThinkingLevelLow:
		budget = 4096
	case ThinkingLevelMedium:
		budget = 10000
	case ThinkingLevelHigh:
		budget = 24000
	case ThinkingLevelXHigh, ThinkingLevelMax:
		budget = 32000
	default:
		return 0, maxTokens
	}
	adjustedMax = maxTokens
	if adjustedMax <= budget {
		if adjustedMax > 2048 {
			budget = adjustedMax - 1024
		} else {
			adjustedMax = budget + 4096
		}
	}
	return budget, adjustedMax
}

func appendAnthropic(messages []any, role string, content []any) []any {
	if len(content) == 0 {
		return messages
	}
	if len(messages) > 0 {
		if prior, ok := messages[len(messages)-1].(JSONObject); ok && prior["role"] == role {
			if existing, ok := prior["content"].([]any); ok {
				prior["content"] = append(existing, content...)
				return messages
			}
		}
	}
	return append(messages, JSONObject{"role": role, "content": content})
}

func anthropicUserBlocks(content []UserContentBlock) []any {
	var blocks []any
	for _, item := range content {
		switch item := item.(type) {
		case TextContent:
			if item.Text != "" {
				blocks = append(blocks, JSONObject{"type": "text", "text": item.Text})
			}
		case ImageContent:
			blocks = append(blocks, JSONObject{"type": "image", "source": JSONObject{"type": "base64", "media_type": item.MimeType, "data": item.Data}})
		}
	}
	return blocks
}
func readAnthropic(ctx context.Context, model *Model, o StreamOptions, reader io.Reader, w *streamWriter) error {
	type usage struct {
		Input      *int `json:"input_tokens"`
		Output     *int `json:"output_tokens"`
		CacheRead  *int `json:"cache_read_input_tokens"`
		CacheWrite *int `json:"cache_creation_input_tokens"`
	}
	updateUsage := func(value usage) {
		for _, field := range []struct {
			from *int
			to   *int
		}{{value.Input, &w.message.Usage.Input}, {value.Output, &w.message.Usage.Output}, {value.CacheRead, &w.message.Usage.CacheRead}, {value.CacheWrite, &w.message.Usage.CacheWrite}} {
			if field.from != nil {
				*field.to = *field.from
			}
		}
		u := &w.message.Usage
		u.TotalTokens = u.Input + u.Output + u.CacheRead + u.CacheWrite
	}
	type block struct {
		index int
		args  string
		tool  bool
	}
	blocks := make(map[int]block)
	for raw, err := range streamSSE(reader) {
		if err != nil {
			return err
		}
		var event struct {
			Type    string `json:"type"`
			Index   int    `json:"index"`
			Usage   usage  `json:"usage"`
			Message struct {
				ID    string `json:"id"`
				Model string `json:"model"`
				Usage usage  `json:"usage"`
			} `json:"message"`
			Content struct {
				Type     string         `json:"type"`
				Text     string         `json:"text"`
				Thinking string         `json:"thinking"`
				ID       string         `json:"id"`
				Name     string         `json:"name"`
				Input    jsontext.Value `json:"input"`
			} `json:"content_block"`
			Delta struct {
				Type      string `json:"type"`
				Text      string `json:"text"`
				Thinking  string `json:"thinking"`
				Signature string `json:"signature"`
				JSON      string `json:"partial_json"`
				Stop      string `json:"stop_reason"`
			} `json:"delta"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(raw, &event); err != nil {
			return err
		}
		if o.OnProviderStreamEvent != nil {
			var value JSONObject
			if err := json.Unmarshal(raw, &value); err != nil {
				return err
			}
			if err := o.OnProviderStreamEvent(ctx, value, model); err != nil {
				return err
			}
		}
		switch event.Type {
		case "message_start":
			w.message.ResponseID, w.message.ResponseModel = event.Message.ID, event.Message.Model
			updateUsage(event.Message.Usage)
		case "content_block_start":
			var item block
			switch content := event.Content; content.Type {
			case "text":
				item.index = w.append(TextContent{Text: content.Text})
			case "thinking":
				item.index = w.append(ThinkingContent{Thinking: content.Thinking})
			case "tool_use":
				item.index = w.append(ToolCall{ID: content.ID, Name: content.Name})
				item.tool = true
				if string(content.Input) != "{}" {
					item.args = string(content.Input)
				}
			default:
				continue
			}
			blocks[event.Index] = item
		case "content_block_delta":
			item, ok := blocks[event.Index]
			if !ok {
				continue
			}
			switch delta := event.Delta; delta.Type {
			case "text_delta":
				if err := w.text(item.index, delta.Text); err != nil {
					return err
				}
			case "thinking_delta":
				if err := w.thinking(item.index, delta.Thinking); err != nil {
					return err
				}
			case "signature_delta":
				if current, ok := w.message.Content[item.index].(ThinkingContent); ok {
					current.ThinkingSignature += delta.Signature
					w.message.Content[item.index] = current
				}
			case "input_json_delta":
				item.args += delta.JSON
				blocks[event.Index] = item
				w.emit(ToolCallDeltaEvent{ContentIndex: item.index, Delta: delta.JSON, Partial: w.snapshot()})
			}
		case "content_block_stop":
			if item, ok := blocks[event.Index]; ok && item.tool {
				if err := w.args(item.index, item.args); err != nil {
					return err
				}
			}
		case "message_delta":
			updateUsage(event.Usage)
			w.message.RawStopReason = event.Delta.Stop
		case "message_stop":
			switch w.message.RawStopReason {
			case "max_tokens":
				w.finish(StopReasonLength)
			case "tool_use":
				w.finish(StopReasonToolUse)
			default:
				w.finish(StopReasonStop)
			}
			return nil
		case "error":
			return fmt.Errorf("%s", cmp.Or(event.Error.Message, "Anthropic stream failed"))
		}
	}
	return nil
}
