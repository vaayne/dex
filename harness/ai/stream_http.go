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

func providerRequest(ctx context.Context, model *Model, options StreamOptions, endpoint, accept string, payload any, headers map[string]string, encoding ...json.Options) (*http.Request, error) {
	opts := append([]json.Options{json.Deterministic(true)}, encoding...)
	raw, err := json.Marshal(payload, opts...)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", accept)
	// Bind automatic conversation headers to the service and its exact inference path.
	const sessionHeader = "X-Opencode-Session"
	if options.SessionID != "" && openCodeSessionTarget(model, endpoint) {
		request.Header.Set(sessionHeader, options.SessionID)
	}
	for _, group := range []map[string]string{headers, model.ProviderMeta.Headers, options.Headers} {
		for k, v := range group {
			if v == "" && strings.EqualFold(k, sessionHeader) {
				request.Header.Del(k)
			} else {
				request.Header.Set(k, v)
			}
		}
	}
	return request, nil
}

func openCodeSessionTarget(model *Model, endpoint string) bool {
	const root = "https://opencode.ai/inference/"
	base := root
	switch model.ProviderMeta.DirectoryID {
	case "opencode-go":
		base += "go/"
	case "opencode":
	default:
		return false
	}
	switch endpoint {
	case base + "openai/v1/chat/completions", base + "openai/v1/responses", base + "anthropic/v1/messages", base + "anthropic/messages":
		return true
	}
	id := strings.TrimPrefix(model.ID, "models/")
	return model.ProviderMeta.API == APIGoogleGenerativeAI && openCodeGoogleModel(model.ProviderMeta.DirectoryID, id) &&
		endpoint == base+"google/v1beta/models/"+id+":streamGenerateContent?alt=sse"
}

type streamConsumer func(io.Reader, *streamWriter) error

var directProviderClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}}

func consumeProvider(ctx context.Context, model *Model, options StreamOptions, request *http.Request, consumer streamConsumer) *AssistantMessageEventStream {
	out := NewAssistantMessageEventStream()
	go func() {
		writer := &streamWriter{out: out, message: ResponseMessage(model)}
		client := *cmp.Or(options.Fetch, directProviderClient)
		client.CheckRedirect = directProviderClient.CheckRedirect
		response, err := client.Do(request)
		if err != nil {
			FailResponse(ctx, out, writer.message, err)
			return
		}
		defer response.Body.Close()
		headers := make(map[string]string, len(response.Header))
		for key, values := range response.Header {
			headers[key] = strings.Join(values, ", ")
		}
		if options.OnResponse != nil {
			if err := options.OnResponse(ctx, ProviderResponse{Status: response.StatusCode, Headers: headers}, model); err != nil {
				FailResponse(ctx, out, writer.message, err)
				return
			}
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			var wire struct {
				Error struct {
					Code    any    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
				Message string `json:"message"`
			}
			if raw, err := io.ReadAll(io.LimitReader(response.Body, 65536)); err == nil {
				_ = json.Unmarshal(raw, &wire)
			}
			code, _ := wire.Error.Code.(string)
			writer.message.FailureResponse = &ProviderResponse{Status: response.StatusCode, Headers: headers}
			FailResponse(ctx, out, writer.message, fmt.Errorf("%s HTTP %d: %s", model.ProviderMeta.API, response.StatusCode, cmp.Or(wire.Error.Message, wire.Message, code, http.StatusText(response.StatusCode))))
			return
		}
		writer.contentType = response.Header.Get("Content-Type")
		writer.emit(EventStart, 0, "")
		if err := consumer(response.Body, writer); err != nil {
			FailResponse(ctx, out, writer.message, err)
			return
		}
		if writer.message.StopReason == StopReasonPending {
			FailResponse(ctx, out, writer.message, fmt.Errorf("provider ended the stream before its terminal event"))
			return
		}
		_ = out.Push(StreamEvent{Type: EventDone, Reason: writer.message.StopReason, Message: writer.message})
	}()
	return out
}

type streamWriter struct {
	contentType string
	out         *AssistantMessageEventStream
	message     *AssistantMessage
}

func (w *streamWriter) emit(kind AssistantEventType, index int, delta string) {
	_ = w.out.Push(StreamEvent{Type: kind, ContentIndex: index, Delta: delta, Message: w.message})
}

func (w *streamWriter) append(block AssistantContentBlock) int {
	index := len(w.message.Content)
	w.message.Content = append(w.message.Content, block)
	switch block.(type) {
	case TextContent:
		w.emit(EventTextStart, index, "")
	case ThinkingContent:
		w.emit(EventThinkingStart, index, "")
	case ToolCall:
		w.emit(EventToolCallStart, index, "")
	}
	return index
}

func (w *streamWriter) text(index int, delta string) error {
	item, ok := w.block(index).(TextContent)
	if !ok {
		return fmt.Errorf("provider emitted a text fragment for a different block type")
	}
	item.Text += delta
	w.message.Content[index] = item
	w.emit(EventTextDelta, index, delta)
	return nil
}

func (w *streamWriter) thinking(index int, delta string) error {
	item, ok := w.block(index).(ThinkingContent)
	if !ok {
		return fmt.Errorf("provider emitted a thinking fragment for a different block type")
	}
	item.Thinking += delta
	w.message.Content[index] = item
	w.emit(EventThinkingDelta, index, delta)
	return nil
}

func (w *streamWriter) args(index int, raw string) error {
	call, ok := w.block(index).(ToolCall)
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
	w.emit(EventToolCallEnd, index, "")
	return nil
}

func (w *streamWriter) block(index int) AssistantContentBlock {
	if index < 0 || index >= len(w.message.Content) {
		return nil
	}
	return w.message.Content[index]
}

func (w *streamWriter) finish(reason StopReason) {
	if reason == StopReasonStop && slices.ContainsFunc(w.message.Content, func(b AssistantContentBlock) bool {
		_, ok := b.(ToolCall)
		return ok
	}) {
		reason = StopReasonToolUse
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
