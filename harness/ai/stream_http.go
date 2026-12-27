package ai

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"iter"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

var endpointPlaceholderRe = regexp.MustCompile(`\{([A-Z0-9_]+)\}`)

// resolveEndpointBaseURL resolves dynamic provider base URLs and template placeholders
// without silently redirecting unconfigured built-in providers to another vendor's host.
func resolveEndpointBaseURL(model *Model, options StreamOptions, defaultBase, defaultProvider string) (string, error) {
	base := strings.TrimSpace(model.ProviderMeta.BaseURL)
	providerID := model.ProviderMeta.ProviderID
	if providerID == "azure" && base == "" {
		if explicit := strings.TrimSpace(options.Env["AZURE_OPENAI_BASE_URL"]); explicit != "" {
			base = explicit
		} else if resource := strings.TrimSpace(options.Env["AZURE_OPENAI_RESOURCE_NAME"]); resource != "" {
			base = "https://" + resource + ".openai.azure.com/openai/v1"
		} else {
			return "", fmt.Errorf("azure base URL is not configured for %s (set AZURE_OPENAI_BASE_URL or AZURE_OPENAI_RESOURCE_NAME)", model.ID)
		}
	}
	if base == "" {
		if defaultBase != "" && (providerID == "" || providerID == defaultProvider) {
			base = defaultBase
		} else {
			return "", fmt.Errorf("base URL is not configured for provider %q model %q", providerID, model.ID)
		}
	}
	var missing []string
	resolved := endpointPlaceholderRe.ReplaceAllStringFunc(base, func(match string) string {
		name := match[1 : len(match)-1]
		if value := strings.TrimSpace(options.Env[name]); value != "" {
			return value
		}
		if !slices.Contains(missing, name) {
			missing = append(missing, name)
		}
		return match
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("unresolved endpoint placeholder(s) for %s/%s: %s", providerID, model.ID, strings.Join(missing, ", "))
	}
	return resolved, nil
}

// resolveMappedThinking maps a requested ThinkingLevel using model.ThinkingLevelMap
// when present, omitting unmapped "off" values so literal "off" is never sent.
func resolveMappedThinking(model *Model, level ThinkingLevel) (string, bool) {
	if level == "" {
		return "", false
	}
	if model != nil && len(model.ThinkingLevelMap) > 0 {
		if mapped, defined := model.ThinkingLevelMap[ModelThinkingLevel(level)]; defined {
			if mapped == nil || *mapped == "" {
				return "", false
			}
			return *mapped, true
		}
	}
	if level == ThinkingLevel(ThinkingOff) {
		return "", false
	}
	return string(level), true
}

func providerRequest(ctx context.Context, model *Model, options StreamOptions, endpoint, accept string, payload any, headers map[string]string) (*http.Request, error) {
	if options.OnPayload != nil {
		override, err := options.OnPayload(payload, model)
		if err != nil {
			return nil, err
		}
		if override != nil {
			payload = override
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", accept)
	for k, v := range headers {
		request.Header.Set(k, v)
	}
	for k, v := range model.ProviderMeta.Headers {
		request.Header.Set(k, v)
	}
	for k, v := range options.Headers {
		if v == nil {
			request.Header.Del(k)
		} else {
			request.Header.Set(k, *v)
		}
	}
	return request, nil
}

type streamConsumer func(io.Reader, *streamWriter) error

func consumeProvider(ctx context.Context, model *Model, options StreamOptions, request *http.Request, consumer streamConsumer) *AssistantMessageEventStream {
	out := NewAssistantMessageEventStream()
	go func() {
		writer := &streamWriter{ctx: ctx, out: out, message: responseMessage(model)}
		response, err := cmp.Or(options.Fetch, http.DefaultClient).Do(request)
		if err != nil {
			failResponse(ctx, out, writer.message, err)
			return
		}
		defer response.Body.Close()
		headers := make(map[string]string, len(response.Header))
		for key, values := range response.Header {
			headers[key] = strings.Join(values, ", ")
		}
		if options.OnResponse != nil {
			if err := options.OnResponse(ctx, ProviderResponse{Status: response.StatusCode, Headers: headers}, model); err != nil {
				failResponse(ctx, out, writer.message, err)
				return
			}
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			var wire struct {
				Error   struct{ Code, Message string } `json:"error"`
				Message string                         `json:"message"`
			}
			if raw, err := io.ReadAll(io.LimitReader(response.Body, 65536)); err == nil {
				_ = json.Unmarshal(raw, &wire)
			}
			writer.message.FailureResponse = &ProviderResponse{Status: response.StatusCode, Headers: headers}
			failResponse(ctx, out, writer.message, fmt.Errorf("%s HTTP %d: %s", model.ProviderMeta.API, response.StatusCode, cmp.Or(wire.Error.Message, wire.Message, wire.Error.Code, http.StatusText(response.StatusCode))))
			return
		}
		writer.contentType = response.Header.Get("Content-Type")
		writer.emit(StartEvent{Partial: writer.snapshot()})
		if err := consumer(response.Body, writer); err != nil {
			failResponse(ctx, out, writer.message, err)
			return
		}
		if writer.message.StopReason == StopReasonPending {
			failResponse(ctx, out, writer.message, fmt.Errorf("provider ended the stream before its terminal event"))
			return
		}
		_ = out.Push(DoneEvent{Reason: writer.message.StopReason, Message: writer.message})
	}()
	return out
}

type streamWriter struct {
	contentType string
	ctx         context.Context
	out         *AssistantMessageEventStream
	message     *AssistantMessage
}

func (w *streamWriter) snapshot() *AssistantMessage {
	cloned := *w.message
	cloned.Content = slices.Clone(cloned.Content)
	return &cloned
}
func (w *streamWriter) emit(event AssistantMessageEvent) { _ = w.out.Push(event) }
func (w *streamWriter) append(block AssistantContentBlock) int {
	index := len(w.message.Content)
	w.message.Content = append(w.message.Content, block)
	switch block.(type) {
	case TextContent:
		w.emit(TextStartEvent{ContentIndex: index, Partial: w.snapshot()})
	case ThinkingContent:
		w.emit(ThinkingStartEvent{ContentIndex: index, Partial: w.snapshot()})
	case ToolCall:
		w.emit(ToolCallStartEvent{ContentIndex: index, Partial: w.snapshot()})
	}
	return index
}
func (w *streamWriter) text(index int, delta string) error {
	if index < 0 || index >= len(w.message.Content) {
		return fmt.Errorf("unknown text block %d", index)
	}
	item, ok := w.message.Content[index].(TextContent)
	if !ok {
		return fmt.Errorf("provider emitted a text fragment for a different block type")
	}
	item.Text += delta
	w.message.Content[index] = item
	w.emit(TextDeltaEvent{ContentIndex: index, Delta: delta, Partial: w.snapshot()})
	return nil
}
func (w *streamWriter) thinking(index int, delta string) error {
	if index < 0 || index >= len(w.message.Content) {
		return fmt.Errorf("unknown thinking block %d", index)
	}
	item, ok := w.message.Content[index].(ThinkingContent)
	if !ok {
		return fmt.Errorf("provider emitted a thinking fragment for a different block type")
	}
	item.Thinking += delta
	w.message.Content[index] = item
	w.emit(ThinkingDeltaEvent{ContentIndex: index, Delta: delta, Partial: w.snapshot()})
	return nil
}
func (w *streamWriter) args(index int, raw string) error {
	if index < 0 || index >= len(w.message.Content) {
		return fmt.Errorf("unknown tool block %d", index)
	}
	call, ok := w.message.Content[index].(ToolCall)
	if !ok {
		return fmt.Errorf("provider emitted tool arguments for a different block type")
	}
	if raw == "" {
		raw = "{}"
	}
	if err := json.Unmarshal([]byte(raw), &call.Arguments); err != nil || call.Arguments == nil {
		call.Arguments = JSONObject{}
		call.ArgumentsError = "Provider returned invalid tool arguments."
	}
	w.message.Content[index] = call
	w.emit(ToolCallEndEvent{ContentIndex: index, ToolCall: call, Partial: w.snapshot()})
	return nil
}
func (w *streamWriter) finish(reason StopReason) {
	if reason == StopReasonStop {
		for _, block := range w.message.Content {
			if _, ok := block.(ToolCall); ok {
				reason = StopReasonToolUse
				break
			}
		}
	}
	w.message.StopReason = reason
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
