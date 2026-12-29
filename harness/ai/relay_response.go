package ai

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func (w *streamWriter) diagnostics(ds []types.ConversionDiagnostic) {
	for _, d := range ds {
		w.message.Diagnostics = append(w.message.Diagnostics, JSONObject{"code": d.Code, "path": d.Path, "severity": string(d.Severity), "from": string(d.From), "to": string(d.To), "message": d.Message})
	}
}

func wireResponse(format types.RelayFormat, stream bool) any {
	switch format {
	case types.RelayFormatClaude:
		return new(dto.ClaudeResponse)
	case types.RelayFormatOpenAIResponses:
		if stream {
			return new(dto.ResponsesStreamResponse)
		}
		return new(dto.OpenAIResponsesResponse)
	case types.RelayFormatOpenAI:
		if stream {
			return new(dto.ChatCompletionsStreamResponse)
		}
		return new(dto.OpenAITextResponse)
	}
	return nil
}

func (w *streamWriter) readRelay(ctx context.Context, meta *convmeta.Values, format types.RelayFormat, reader io.Reader, model *Model) error {
	var reasoning completionReasoning
	a := relayOutput{streamWriter: w, textIndex: -1, thinkingIndex: -1, calls: map[int]int{}, args: map[int]string{}}
	if strings.HasPrefix(w.contentType, "application/json") || (!meta.IsStream && !strings.HasPrefix(w.contentType, "text/event-stream")) {
		meta.IsStream = false
		value := wireResponse(format, false)
		var opts json.Options
		if format == types.RelayFormatOpenAI {
			opts = json.WithUnmarshalers(json.UnmarshalFunc(unmarshalCompletionUsage))
		}
		if err := json.UnmarshalRead(io.LimitReader(reader, 16<<20), value, opts); err != nil {
			return err
		}
		var signed *dto.ClaudeMediaMessage
		switch v := value.(type) {
		case *dto.OpenAIResponsesResponse:
			if v.Error != nil || string(v.Status) == `"failed"` {
				return fmt.Errorf("responses provider error: %v", v.Error)
			}
		case *dto.ClaudeResponse:
			for i, block := range v.Content {
				if block.Type == "redacted_thinking" {
					return fmt.Errorf("unsupported redacted thinking")
				}
				if block.Signature != "" {
					// RelayKit flattens JSON reasoning before text and tool calls.
					if i != 0 || block.Type != "thinking" || block.Thinking == nil {
						return fmt.Errorf("unsupported signed thinking layout")
					}
					signed = &block
				}
			}
			if v.Error != nil || v.Type == "error" {
				return fmt.Errorf("claude provider error: %v", v.Error)
			}
		}
		result, err := relayconvert.ConvertResponse(ctx, meta, types.RelayFormatOpenAI, value)
		if err != nil {
			return err
		}
		w.diagnostics(result.Diagnostics)
		msg, ok := result.Value.(*dto.OpenAITextResponse)
		if !ok {
			return fmt.Errorf("unexpected relay response %T", result.Value)
		}
		if msg.Error != nil {
			return fmt.Errorf("provider returned an error: %v", msg.Error)
		}
		w.message.ResponseID, w.message.ResponseModel = msg.Id, msg.Model
		for _, choice := range msg.Choices {
			if choice.Index != 0 {
				continue
			}
			if err := a.content(choice.GetReasoningContent(), choice.StringContent()); err != nil {
				return err
			}
			if signed != nil {
				if a.thinkingIndex < 0 || a.message.Content[a.thinkingIndex] != (ThinkingContent{Thinking: *signed.Thinking}) {
					return fmt.Errorf("claude signed thinking changed in conversion")
				}
				a.message.Content[a.thinkingIndex] = ThinkingContent{Thinking: *signed.Thinking, ThinkingSignature: signed.Signature}
			}
			for i, call := range choice.ParseToolCalls() {
				a.tool(i, call.ID, call.Function.Name, call.Function.Arguments)
			}
			w.message.RawStopReason = choice.FinishReason
		}
		return a.end(ctx, &msg.Usage)
	}
	meta.IsStream = true
	state, err := relayconvert.NewResponseStreamState(format, types.RelayFormatOpenAI, relayconvert.ResponseStreamOptions{Model: model.ID, IncludeUsage: true})
	if err != nil {
		return err
	}
	defer func() { w.diagnostics(state.Diagnostics()) }()
	var chatUsage *dto.Usage
	a.completions = format == types.RelayFormatOpenAI && model.ProviderMeta.API == APIOpenAICompletions
	if a.completions {
		// A transport failure does not close blocks, but the partial thinking still carries replay data.
		defer func() {
			if a.thinkingIndex >= 0 && w.message.StopReason == StopReasonPending {
				_ = reasoning.finish(&a, model)
			}
		}()
	}
	for raw, err := range streamSSE(reader) {
		if err != nil {
			return err
		}
		if bytes.Equal(raw, []byte("[DONE]")) {
			break
		}
		var event JSONObject
		if err := json.Unmarshal(raw, &event); err != nil {
			return err
		}
		if event["error"] != nil || event["type"] == "error" || event["type"] == "response.failed" {
			return fmt.Errorf("provider stream error: %v", cmp.Or(event["error"], event["message"], event["type"]))
		}
		if format == types.RelayFormatOpenAI && !a.completions {
			if err := reasoning.delta(&a, event); err != nil {
				return err
			}
		}
		value := wireResponse(format, true)
		if err := json.Unmarshal(raw, value); err != nil {
			return err
		}
		if chunk, ok := value.(*dto.ChatCompletionsStreamResponse); ok {
			if a.completions {
				if err := a.completionMetadata(chunk, event, model.ProviderMeta); err != nil {
					return err
				}
				if err := reasoning.delta(&a, event); err != nil {
					return err
				}
			} else if chunk.Usage != nil {
				usage, _ := event["usage"].(JSONObject)
				u := *chunk.Usage
				normalizeCompletionUsage(&u, usage)
				chatUsage = &u
			}
		}
		if v, ok := value.(*dto.ClaudeResponse); ok {
			if v.ContentBlock != nil {
				switch v.ContentBlock.Type {
				case "redacted_thinking":
					return fmt.Errorf("unsupported redacted thinking")
				case "thinking":
					a.thinkingIndex = -1
				}
			}
			if v.Delta != nil && v.Delta.Signature != "" {
				if a.thinkingIndex < 0 {
					return fmt.Errorf("claude signature without thinking")
				}
				thought, ok := a.message.Content[a.thinkingIndex].(ThinkingContent)
				if !ok {
					return fmt.Errorf("invalid thinking block")
				}
				thought.ThinkingSignature += v.Delta.Signature
				a.message.Content[a.thinkingIndex] = thought
			}
		}
		chunks, err := relayconvert.ConvertStreamResponseChunk(ctx, meta, state, value)
		if err != nil {
			return err
		}
		if err := a.chunks(chunks, format); err != nil {
			return err
		}
		if format == types.RelayFormatOpenAIResponses && w.message.RawStopReason != "" {
			break
		}
	}
	if a.completions {
		if err := reasoning.finish(&a, model); err != nil {
			return err
		}
		a.thinkingIndex = -1
		return a.endCompletion(ctx, model.Capabilities.Completions)
	}
	// RelayKit can synthesize a successful finish on EOF. Never commit partial tools.
	if w.message.RawStopReason == "" {
		return fmt.Errorf("provider ended the stream before its terminal event")
	}
	chunks, err := relayconvert.FinalizeStreamResponse(ctx, meta, state)
	if err != nil {
		return err
	}
	if err := a.chunks(chunks, format); err != nil {
		return err
	}
	if format == types.RelayFormatOpenAI {
		if err := reasoning.finish(&a, model); err != nil {
			return err
		}
	}
	if chatUsage != nil {
		return a.end(ctx, chatUsage)
	}
	return a.end(ctx, state.Usage())
}

type relayOutput struct {
	completions  bool
	nativeFinish string
	finishReason string // Unqualified reason used for Completions stop mapping.
	*streamWriter
	textIndex, thinkingIndex int
	calls                    map[int]int
	args                     map[int]string
}

func (a *relayOutput) chunks(chunks []relayconvert.ResponseResult, format types.RelayFormat) error {
	for _, result := range chunks {
		var chunk *dto.ChatCompletionsStreamResponse
		switch value := result.Value.(type) {
		case *dto.ChatCompletionsStreamResponse:
			chunk = value
		case dto.ChatCompletionsStreamResponse:
			chunk = &value
		default:
			return fmt.Errorf("unexpected relay chunk %T", result.Value)
		}
		a.message.ResponseID = cmp.Or(chunk.Id, a.message.ResponseID)
		a.message.ResponseModel = cmp.Or(chunk.Model, a.message.ResponseModel)
		for _, choice := range chunk.Choices {
			if choice.Index != 0 {
				continue
			}
			thought := choice.Delta.GetReasoningContent()
			if format == types.RelayFormatOpenAI {
				thought = ""
			}
			if err := a.content(thought, choice.Delta.GetContentString()); err != nil {
				return err
			}
			for i, t := range choice.Delta.ToolCalls {
				if t.Index != nil {
					i = *t.Index
				}
				a.tool(i, t.ID, t.Function.Name, t.Function.Arguments)
			}
			if choice.FinishReason != nil && *choice.FinishReason != "" {
				a.message.RawStopReason = *choice.FinishReason
				if a.completions {
					// A later native reason can flag an empty reply, but cannot rewrite this finish.
					a.finishReason = *choice.FinishReason
					if a.nativeFinish != "" && a.nativeFinish != a.finishReason {
						a.message.RawStopReason += "." + a.nativeFinish
					}
				}
			}
		}
	}
	return nil
}

func (a *relayOutput) content(thought, text string) error {
	if thought != "" {
		if a.thinkingIndex < 0 {
			a.thinkingIndex = a.append(ThinkingContent{})
		}
		// RelayKit inserts paragraph separators between Claude blocks. A signature seals the original text.
		if block, ok := a.message.Content[a.thinkingIndex].(ThinkingContent); ok && block.ThinkingSignature == "" {
			if err := a.thinking(a.thinkingIndex, thought); err != nil {
				return err
			}
		}
	}
	if text != "" {
		if a.textIndex < 0 {
			a.textIndex = a.append(TextContent{})
		}
		return a.text(a.textIndex, text)
	}
	return nil
}
func (a *relayOutput) tool(index int, id, name, delta string) {
	pos, ok := a.calls[index]
	if !ok {
		pos = a.append(ToolCall{ID: id, Name: name})
		a.calls[index] = pos
	}
	if call, ok := a.message.Content[pos].(ToolCall); ok {
		call.ID = cmp.Or(id, call.ID)
		call.Name = cmp.Or(name, call.Name)
		a.message.Content[pos] = call
	}
	if delta != "" || a.completions {
		a.args[pos] += delta
		a.emit(EventToolCallDelta, pos, delta)
	}
}
func (a *relayOutput) end(ctx context.Context, u *dto.Usage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if u != nil {
		a.setUsage(u)
	}
	var reason StopReason
	switch a.message.RawStopReason {
	case "stop":
		reason = StopReasonStop
	case "tool_calls", "function_call":
		reason = StopReasonToolUse
	case "length":
		reason = StopReasonLength
	default:
		return fmt.Errorf("provider ended with finish reason %q", a.message.RawStopReason)
	}
	if err := a.closeBlocks(); err != nil {
		return err
	}
	a.finish(reason)
	return nil
}

func (a *relayOutput) setUsage(u *dto.Usage) {
	d := u.PromptTokensDetails
	write := cmp.Or(d.CacheWriteTokens, d.CachedCreationTokens)
	a.message.Usage = Usage{Input: max(0, u.PromptTokens-d.CachedTokens-write), Output: u.CompletionTokens, TotalTokens: u.TotalTokens, CacheRead: d.CachedTokens, CacheWrite: write, CacheWrite1h: u.ClaudeCacheCreation1hTokens}
	if n := u.CompletionTokenDetails.ReasoningTokens; n > 0 {
		a.message.Usage.Reasoning = &n
	}
}

func (a *relayOutput) closeBlocks() error {
	for i, b := range a.message.Content {
		switch b.(type) {
		case TextContent:
			a.emit(EventTextEnd, i, "")
		case ThinkingContent:
			a.emit(EventThinkingEnd, i, "")
		case ToolCall:
			if err := a.streamWriter.args(i, a.args[i]); err != nil {
				return err
			}
		}
	}

	return nil
}

// Each usage report replaces the previous snapshot, even on a later stream failure.
func (a *relayOutput) completionMetadata(chunk *dto.ChatCompletionsStreamResponse, event JSONObject, provider ProviderMetadata) error {
	choices, _ := event["choices"].([]any)
	var first JSONObject
	if len(choices) > 0 {
		first, _ = choices[0].(JSONObject)
	}
	// Pi also recognizes regional URLs for response parsing only.
	if provider.DirectoryID == "openrouter" || strings.Contains(provider.BaseURL, "openrouter.ai") {
		native, _ := first["native_finish_reason"].(string)
		a.nativeFinish = cmp.Or(native, a.nativeFinish)
	}
	usage, _ := event["usage"].(JSONObject)
	var u dto.Usage
	if chunk.Usage != nil {
		u = *chunk.Usage
	} else {
		// Some providers attach usage to the first choice instead of the chunk.
		usage, _ = first["usage"].(JSONObject)
		if usage == nil {
			return nil
		}
		data, err := json.Marshal(usage)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &u); err != nil {
			return err
		}
	}
	normalizeCompletionUsage(&u, usage)
	a.setUsage(&u)
	return nil
}

// Completions closes blocks on clean EOF even when the terminal reason is missing or invalid.
func (a *relayOutput) endCompletion(ctx context.Context, compat CompletionsCompat) error {
	if err := a.closeBlocks(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	raw := a.finishReason
	switch raw {
	case "":
		if overrideBool(compat.SupportsFinishReason, true) {
			return fmt.Errorf("stream ended without finish_reason")
		}
		a.finish(StopReasonStop)
	case "stop", "end":
		a.message.StopReason = StopReasonStop
	case "length":
		a.message.StopReason = StopReasonLength
	case "tool_calls", "function_call":
		a.message.StopReason = StopReasonToolUse
	default:
		return fmt.Errorf("provider finish_reason: %s", raw)
	}
	if a.message.StopReason == StopReasonStop && strings.EqualFold(a.nativeFinish, "MALFORMED_RESPONSE") {
		for _, b := range a.message.Content {
			switch item := b.(type) {
			case ToolCall:
				return nil
			case TextContent:
				if strings.TrimSpace(item.Text) != "" {
					return nil
				}
			}
		}
		return fmt.Errorf("OpenRouter returned an empty response (native_finish_reason: %s)", a.nativeFinish)
	}
	return nil
}
