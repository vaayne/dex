package ai

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/url"
)

func OpenAIResponsesAPI() *ProviderStreams {
	return &ProviderStreams{Stream: streamOpenAIResponses, StreamSimple: streamOpenAIResponses}
}

func streamOpenAIResponses(ctx context.Context, model *Model, t TranscriptContext, o StreamOptions) (*AssistantMessageEventStream, error) {
	var input, tools []any
	payload := JSONObject{"model": model.ID, "stream": true, "store": false}
	if system := GetCurrentSystemMessage(t.messages); system != nil {
		if text := GetSystemMessageText(*system); text != "" {
			payload["instructions"] = text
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
				case ToolCall:
					raw, err := json.Marshal(block.Arguments)
					if err != nil {
						return nil, err
					}
					input = append(input, JSONObject{"type": "function_call", "call_id": block.ID, "name": block.Name, "arguments": string(raw)})
				}
			}
		case ToolResultMessage:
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
	if input == nil {
		input = []any{}
	}
	payload["input"] = input
	if len(tools) > 0 {
		payload["tools"] = tools
	}
	if o.MaxTokens > 0 {
		payload["max_output_tokens"] = o.MaxTokens
	}
	if o.TemperatureSet {
		payload["temperature"] = o.Temperature
	}
	if o.ToolChoice != nil {
		payload["tool_choice"] = o.ToolChoice
	}
	if model.ProviderMeta.Reasoning {
		requested := cmp.Or(o.ReasoningEffort, string(o.Thinking))
		if requested == "" || requested == string(ThinkingOff) {
			if mapped, ok := resolveMappedThinking(model, ThinkingLevel(ThinkingOff)); ok {
				payload["reasoning"] = JSONObject{"effort": mapped}
			}
		} else if mapped, ok := resolveMappedThinking(model, ThinkingLevel(requested)); ok {
			payload["reasoning"] = JSONObject{"effort": mapped, "summary": cmp.Or(o.ReasoningSummary, "auto")}
		}
	}
	base, err := resolveEndpointBaseURL(model, o, "https://api.openai.com/v1", "openai")
	if err != nil {
		return nil, err
	}
	endpoint, err := url.JoinPath(base, "responses")
	if err != nil {
		return nil, err
	}
	headers := map[string]string{}
	if o.APIKey != "" && o.APIKey != "none" {
		headers["Authorization"] = "Bearer " + o.APIKey
	}
	request, err := providerRequest(ctx, model, o, endpoint, "text/event-stream", payload, headers)
	if err != nil {
		return nil, err
	}
	return consumeProvider(ctx, model, o, request, func(reader io.Reader, w *streamWriter) error {
		return readResponses(ctx, model, o, reader, w)
	}), nil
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

func readResponses(ctx context.Context, model *Model, o StreamOptions, reader io.Reader, w *streamWriter) error {
	type pending struct {
		index     int
		arguments string
	}
	type position struct {
		item, part int
		kind       string
	}
	blocks := make(map[position]int)
	calls := make(map[int]pending)
	for raw, err := range streamSSE(reader) {
		if err != nil {
			return err
		}
		if bytes.Equal(raw, []byte("[DONE]")) {
			break
		}
		var event struct {
			Type         string `json:"type"`
			OutputIndex  int    `json:"output_index"`
			ContentIndex int    `json:"content_index"`
			SummaryIndex int    `json:"summary_index"`
			Delta        string `json:"delta"`
			Arguments    string `json:"arguments"`
			Message      string `json:"message"`
			Item         struct {
				Type      string `json:"type"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"item"`
			Response struct {
				ID    string `json:"id"`
				Model string `json:"model"`
				Error struct {
					Message string `json:"message"`
				} `json:"error"`
				Incomplete struct {
					Reason string `json:"reason"`
				} `json:"incomplete_details"`
				Usage struct {
					Input        int `json:"input_tokens"`
					Output       int `json:"output_tokens"`
					Total        int `json:"total_tokens"`
					InputDetails struct {
						Cached int `json:"cached_tokens"`
					} `json:"input_tokens_details"`
				} `json:"usage"`
			} `json:"response"`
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
		case "response.created":
			w.message.ResponseID, w.message.ResponseModel = event.Response.ID, event.Response.Model
		case "response.output_text.delta", "response.refusal.delta", "response.reasoning_summary_text.delta":
			part := event.ContentIndex
			thinking := event.Type == "response.reasoning_summary_text.delta"
			if thinking {
				part = event.SummaryIndex
			}
			key := position{event.OutputIndex, part, event.Type}
			index, ok := blocks[key]
			if !ok {
				if thinking {
					index = w.append(ThinkingContent{})
				} else {
					index = w.append(TextContent{})
				}
				blocks[key] = index
			}
			if thinking {
				if err := w.thinking(index, event.Delta); err != nil {
					return err
				}
			} else if err := w.text(index, event.Delta); err != nil {
				return err
			}
		case "response.output_item.added":
			if event.Item.Type == "function_call" {
				calls[event.OutputIndex] = pending{index: w.append(ToolCall{ID: event.Item.CallID, Name: event.Item.Name}), arguments: event.Item.Arguments}
			}
		case "response.function_call_arguments.delta":
			call, ok := calls[event.OutputIndex]
			if !ok {
				return fmt.Errorf("response sent arguments for unknown tool")
			}
			call.arguments += event.Delta
			calls[event.OutputIndex] = call
			w.emit(ToolCallDeltaEvent{ContentIndex: call.index, Delta: event.Delta, Partial: w.snapshot()})
		case "response.output_item.done", "response.function_call_arguments.done":
			if call, ok := calls[event.OutputIndex]; ok {
				call.arguments = cmp.Or(event.Arguments, event.Item.Arguments, call.arguments)
				calls[event.OutputIndex] = call
			}
		case "response.completed", "response.incomplete":
			for _, call := range calls {
				if err := w.args(call.index, call.arguments); err != nil {
					return err
				}
			}
			u := event.Response.Usage
			w.message.Usage = Usage{Input: u.Input - u.InputDetails.Cached, Output: u.Output, CacheRead: u.InputDetails.Cached, TotalTokens: u.Total}
			reason := StopReasonStop
			if event.Type == "response.incomplete" {
				reason = StopReasonLength
				w.message.RawStopReason = event.Response.Incomplete.Reason
			}
			w.finish(reason)
			return nil
		case "error", "response.failed":
			return fmt.Errorf("%s", cmp.Or(event.Message, event.Response.Error.Message, "response stream failed"))
		}
	}
	return nil
}
