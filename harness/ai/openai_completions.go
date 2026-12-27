package ai

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

func OpenAICompletionsAPI() *ProviderStreams {
	return &ProviderStreams{Stream: streamOpenAICompletions, StreamSimple: streamOpenAICompletions}
}

type chatFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type chatCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function chatFunction `json:"function"`
}

type chatMessage struct {
	Role       string     `json:"role"`
	Content    any        `json:"content,omitzero"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
	ToolCalls  []chatCall `json:"tool_calls,omitempty"`
}

func chatRequest(model *Model, transcript TranscriptContext, options StreamOptions) (map[string]any, error) {
	compat := ModelCompat{}
	if model.ProviderMeta.Compat != nil {
		compat = *model.ProviderMeta.Compat
	}
	var tools []any
	messages := make([]chatMessage, 0, transcript.Len())
	if system := GetCurrentSystemMessage(transcript.messages); system != nil {
		if text := GetSystemMessageText(*system); text != "" {
			role := "system"
			if model.ProviderMeta.Reasoning && compat.SupportsDeveloperRole != nil && *compat.SupportsDeveloperRole {
				role = "developer"
			}
			messages = append(messages, chatMessage{Role: role, Content: text})
		}
		for _, tool := range system.ToolsAdded {
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{
				"name": tool.Name, "description": tool.Description, "parameters": tool.Parameters,
			}})
		}
	}
	for _, message := range transcript.messages {
		switch m := message.(type) {
		case SystemMessage:
		case UserMessage:
			switch c := m.Content.(type) {
			case UserText:
				messages = append(messages, chatMessage{Role: "user", Content: string(c)})
			case UserContentBlocks:
				messages = append(messages, chatMessage{Role: "user", Content: chatUserContent(c)})
			}
		case AssistantMessage:
			msg := chatMessage{Role: "assistant"}
			var text strings.Builder
			for _, block := range m.Content {
				switch block := block.(type) {
				case TextContent:
					text.WriteString(block.Text)
				case ThinkingContent:
					if compat.RequiresThinkingAsText {
						text.WriteString(block.Thinking)
					}
				case ToolCall:
					raw, err := json.Marshal(block.Arguments, json.Deterministic(true))
					if err != nil {
						return nil, err
					}
					msg.ToolCalls = append(msg.ToolCalls, chatCall{ID: block.ID, Type: "function",
						Function: chatFunction{Name: block.Name, Arguments: string(raw)}})
				}
			}
			if text.Len() > 0 || len(msg.ToolCalls) == 0 {
				msg.Content = text.String()
			}
			messages = append(messages, msg)
		case ToolResultMessage:
			msg := chatMessage{Role: "tool", ToolCallID: m.ToolCallID, Content: ContentText(m.Content)}
			if compat.RequiresToolResultName {
				msg.Name = m.ToolName
			}
			messages = append(messages, msg)
			if model.Capabilities.SupportsImages {
				var images UserContentBlocks
				for _, item := range m.Content {
					if image, ok := item.(ImageContent); ok {
						images = append(images, image)
					}
				}
				if len(images) != 0 {
					messages = append(messages, chatMessage{Role: "user", Content: chatUserContent(images)})
				}
			}
		}
	}
	payload := map[string]any{"model": model.ID, "messages": messages, "stream": true}
	if compat.SupportsUsageInStreaming == nil || *compat.SupportsUsageInStreaming {
		payload["stream_options"] = map[string]bool{"include_usage": true}
	}
	if options.MaxTokens > 0 {
		payload[cmp.Or(compat.MaxTokensField, "max_completion_tokens")] = options.MaxTokens
	}
	if options.TemperatureSet {
		payload["temperature"] = options.Temperature
	}
	if len(tools) > 0 {
		payload["tools"] = tools
		if options.ToolChoice != nil {
			payload["tool_choice"] = options.ToolChoice
		}
	}
	if model.ProviderMeta.Reasoning && (compat.SupportsReasoningEffort == nil || *compat.SupportsReasoningEffort) {
		if options.ReasoningEffort != "" {
			if mapped, ok := resolveMappedThinking(model, ThinkingLevel(options.ReasoningEffort)); ok {
				payload["reasoning_effort"] = mapped
			}
		} else if mapped, ok := resolveMappedThinking(model, options.Thinking); ok {
			payload["reasoning_effort"] = mapped
		}
	}
	return payload, nil
}

func chatUserContent(blocks UserContentBlocks) []map[string]any {
	content := make([]map[string]any, 0, len(blocks))
	for _, block := range blocks {
		switch b := block.(type) {
		case TextContent:
			content = append(content, map[string]any{"type": "text", "text": b.Text})
		case ImageContent:
			content = append(content, map[string]any{"type": "image_url", "image_url": map[string]string{
				"url": "data:" + b.MimeType + ";base64," + b.Data,
			}})
		}
	}
	return content
}

func streamOpenAICompletions(ctx context.Context, model *Model, transcript TranscriptContext, options StreamOptions) (*AssistantMessageEventStream, error) {
	payload, err := chatRequest(model, transcript, options)
	if err != nil {
		return nil, err
	}
	base, err := resolveEndpointBaseURL(model, options, "https://api.openai.com/v1", "openai")
	if err != nil {
		return nil, err
	}
	endpoint, err := url.JoinPath(base, "chat/completions")
	if err != nil {
		return nil, err
	}
	var body any = payload
	if options.OnPayload != nil {
		override, err := options.OnPayload(body, model)
		if err != nil {
			return nil, err
		}
		if override != nil {
			body = override
		}
	}
	raw, err := json.Marshal(body, json.Deterministic(true))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if options.APIKey != "" && options.APIKey != "none" {
		req.Header.Set("Authorization", "Bearer "+options.APIKey)
	}
	for name, value := range model.ProviderMeta.Headers {
		req.Header.Set(name, value)
	}
	for name, value := range options.Headers {
		if value == nil {
			req.Header.Del(name)
		} else {
			req.Header.Set(name, *value)
		}
	}
	out := NewAssistantMessageEventStream()
	go consumeChat(ctx, model, options, req, out)
	return out, nil
}

type chatChunk struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Content            string `json:"content"`
			Reasoning          string `json:"reasoning_content"`
			AlternateReasoning string `json:"reasoning"`
			Tools              []struct {
				Index    int `json:"index"`
				chatCall `json:",inline"`
			} `json:"tool_calls"`
		} `json:"delta"`
		Finish string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		Prompt        int `json:"prompt_tokens"`
		Generated     int `json:"completion_tokens"`
		Total         int `json:"total_tokens"`
		PromptDetails struct {
			Cached int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func consumeChat(ctx context.Context, model *Model, options StreamOptions, req *http.Request, out *AssistantMessageEventStream) {
	final := responseMessage(model)
	fail := func(err error) { failResponse(ctx, out, final, err) }
	body, err := cmp.Or(options.Fetch, http.DefaultClient).Do(req)
	if err != nil {
		fail(err)
		return
	}
	defer body.Body.Close()
	headers := make(map[string]string, len(body.Header))
	for key, values := range body.Header {
		headers[key] = strings.Join(values, ", ")
	}
	if options.OnResponse != nil {
		if err := options.OnResponse(ctx, ProviderResponse{Status: body.StatusCode, Headers: headers}, model); err != nil {
			fail(err)
			return
		}
	}
	if body.StatusCode < 200 || body.StatusCode > 299 {
		final.FailureResponse = &ProviderResponse{Status: body.StatusCode, Headers: headers}
		fail(fmt.Errorf("chat completions returned HTTP %d", body.StatusCode))
		return
	}
	snapshot := func() *AssistantMessage {
		cloned := *final
		cloned.Content = slices.Clone(final.Content)
		return &cloned
	}
	_ = out.Push(StartEvent{Partial: snapshot()})
	textIndex, thinkingIndex := -1, -1
	type pendingCall struct {
		index int
		chatFunction
	}
	calls := make(map[int]pendingCall)
	for raw, err := range streamSSE(body.Body) {
		if err != nil {
			fail(err)
			return
		}
		if bytes.Equal(raw, []byte("[DONE]")) {
			break
		}
		var chunk chatChunk
		if err := json.Unmarshal(raw, &chunk); err != nil {
			fail(err)
			return
		}
		if chunk.Error != nil {
			fail(errors.New(chunk.Error.Message))
			return
		}
		if options.OnProviderStreamEvent != nil {
			var event any
			if err := json.Unmarshal(raw, &event); err != nil {
				fail(err)
				return
			}
			if err := options.OnProviderStreamEvent(ctx, event, model); err != nil {
				fail(err)
				return
			}
		}
		final.ResponseID = cmp.Or(chunk.ID, final.ResponseID)
		final.ResponseModel = cmp.Or(chunk.Model, final.ResponseModel)
		if usage := chunk.Usage; usage != nil {
			final.Usage.Input = max(0, usage.Prompt-usage.PromptDetails.Cached)
			final.Usage.Output, final.Usage.TotalTokens = usage.Generated, usage.Total
			final.Usage.CacheRead = usage.PromptDetails.Cached
		}
		for _, choice := range chunk.Choices {
			if choice.Index != 0 {
				continue
			}
			d := choice.Delta
			if reasoning := cmp.Or(d.Reasoning, d.AlternateReasoning); reasoning != "" {
				if thinkingIndex == -1 {
					thinkingIndex = len(final.Content)
					final.Content = append(final.Content, ThinkingContent{})
					_ = out.Push(ThinkingStartEvent{ContentIndex: thinkingIndex, Partial: snapshot()})
				}
				if block, ok := final.Content[thinkingIndex].(ThinkingContent); ok {
					block.Thinking += reasoning
					final.Content[thinkingIndex] = block
				}
				_ = out.Push(ThinkingDeltaEvent{ContentIndex: thinkingIndex, Delta: reasoning, Partial: snapshot()})
			}
			if d.Content != "" {
				if textIndex == -1 {
					textIndex = len(final.Content)
					final.Content = append(final.Content, TextContent{})
					_ = out.Push(TextStartEvent{ContentIndex: textIndex, Partial: snapshot()})
				}
				if block, ok := final.Content[textIndex].(TextContent); ok {
					block.Text += d.Content
					final.Content[textIndex] = block
				}
				_ = out.Push(TextDeltaEvent{ContentIndex: textIndex, Delta: d.Content, Partial: snapshot()})
			}
			for _, tool := range d.Tools {
				call, exists := calls[tool.Index]
				if !exists {
					call.index = len(final.Content)
					final.Content = append(final.Content, ToolCall{ID: tool.ID, Name: tool.Function.Name})
					_ = out.Push(ToolCallStartEvent{ContentIndex: call.index, Partial: snapshot()})
				}
				if block, ok := final.Content[call.index].(ToolCall); ok {
					block.ID = cmp.Or(tool.ID, block.ID)
					block.Name = cmp.Or(tool.Function.Name, block.Name)
					call.Arguments += tool.Function.Arguments
					calls[tool.Index] = call
					final.Content[call.index] = block
				}
				if tool.Function.Arguments != "" {
					_ = out.Push(ToolCallDeltaEvent{ContentIndex: call.index, Delta: tool.Function.Arguments, Partial: snapshot()})
				}
			}
			if choice.Finish != "" {
				final.RawStopReason = choice.Finish
			}
		}
	}
	if err := ctx.Err(); err != nil {
		fail(err)
		return
	}
	switch final.RawStopReason {
	case "stop":
		final.StopReason = StopReasonStop
	case "length":
		final.StopReason = StopReasonLength
	case "tool_calls", "function_call":
		final.StopReason = StopReasonToolUse
	default:
		fail(fmt.Errorf("chat completions ended with finish reason %q", final.RawStopReason))
		return
	}
	if textIndex >= 0 {
		if block, ok := final.Content[textIndex].(TextContent); ok {
			_ = out.Push(TextEndEvent{ContentIndex: textIndex, Content: block.Text, Partial: snapshot()})
		}
	}
	if thinkingIndex >= 0 {
		if block, ok := final.Content[thinkingIndex].(ThinkingContent); ok {
			_ = out.Push(ThinkingEndEvent{ContentIndex: thinkingIndex, Content: block.Thinking, Partial: snapshot()})
		}
	}
	for i, block := range final.Content {
		call, ok := block.(ToolCall)
		if !ok {
			continue
		}
		for _, pending := range calls {
			if pending.index == i {
				if err := json.Unmarshal([]byte(pending.Arguments), &call.Arguments); err != nil {
					call.ArgumentsError = err.Error()
				}
				break
			}
		}
		final.Content[i] = call
		_ = out.Push(ToolCallEndEvent{ContentIndex: i, ToolCall: call, Partial: snapshot()})
	}
	_ = out.Push(DoneEvent{Reason: final.StopReason, Message: final})
}

func streamSSE(reader io.Reader) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 4096), 4<<20)
		var data []byte
		for scanner.Scan() {
			line := scanner.Bytes()
			switch {
			case len(line) == 0:
				if len(data) > 0 && !yield(data, nil) {
					return
				}
				data = nil
			case bytes.HasPrefix(line, []byte("data:")):
				if len(data) > 0 {
					data = append(data, '\n')
				}
				data = append(data, bytes.TrimPrefix(line[5:], []byte(" "))...)
				if len(data) > 4<<20 {
					yield(nil, fmt.Errorf("provider event exceeds 4 MiB"))
					return
				}
			}
		}
		if err := scanner.Err(); err != nil {
			yield(nil, err)
		} else if len(data) > 0 {
			yield(data, nil)
		}
	}
}
