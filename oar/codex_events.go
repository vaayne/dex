package oar

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrNotFound reports a missing provider executable.
var ErrNotFound = errors.New("oar: executable not found")

// FrameBody is one relayed OAR frame: the native app-server notification and
// the events that Dex consumes.
type FrameBody struct {
	Type   string          `json:"type"`
	Native json.RawMessage `json:"native"`
	Events []EventBody     `json:"events"`
}

// EventBody is the flat event shape consumed by the engine.
type EventBody struct {
	Kind         string          `json:"kind"`
	MessageID    string          `json:"messageId,omitempty"`
	Phase        string          `json:"phase,omitempty"`
	Text         string          `json:"text,omitempty"`
	Content      json.RawMessage `json:"content,omitempty"`
	CallID       string          `json:"callId,omitempty"`
	Tool         string          `json:"tool,omitempty"`
	Server       string          `json:"server,omitempty"`
	ToolName     string          `json:"toolName,omitempty"`
	Input        string          `json:"input,omitempty"`
	OutputDelta  string          `json:"outputDelta,omitempty"`
	Status       string          `json:"status,omitempty"`
	Result       string          `json:"result,omitempty"`
	ExitCode     json.RawMessage `json:"exitCode,omitempty"`
	Reason       string          `json:"reason,omitempty"`
	Attempt      *int            `json:"attempt,omitempty"`
	Outcome      json.RawMessage `json:"outcome,omitempty"`
	Usage        *UsageReport    `json:"usage,omitempty"`
	Model        string          `json:"model,omitempty"`
	Effort       json.RawMessage `json:"effort,omitempty"`
	ServiceTier  string          `json:"serviceTier,omitempty"`
	ServerStatus string          `json:"-"`
}

// TurnOutcome is the terminal classification of one Codex turn.
type TurnOutcome struct {
	Kind    string `json:"kind"`
	Failure string `json:"failure,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Status  *int   `json:"status,omitempty"`
}

// ReasoningContent is the text or redacted reasoning payload.
type ReasoningContent struct {
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
}

// TokenTotals carries reported token counts in the OAR field names.
type TokenTotals struct {
	Input      int64  `json:"input"`
	Output     int64  `json:"output"`
	Reasoning  *int64 `json:"reasoning,omitempty"`
	CacheRead  *int64 `json:"cacheRead,omitempty"`
	CacheWrite *int64 `json:"cacheWrite,omitempty"`
}

// ContextUsage is the native context fullness snapshot.
type ContextUsage struct {
	Tokens        *int64   `json:"tokens"`
	ContextWindow *int64   `json:"contextWindow"`
	Percent       *float64 `json:"percent,omitempty"`
}

// UsageReport carries running totals and context fullness.
type UsageReport struct {
	Context *ContextUsage `json:"context,omitempty"`
	Tokens  *TokenTotals  `json:"tokens,omitempty"`
	Total   *TokenTotals  `json:"total,omitempty"`
}

// CodexProjectionState is the fold state for Codex app-server notifications.
type CodexProjectionState struct {
	RootThreadID    string
	lastErrorDetail string
	retries         map[string]int
	messages        map[string]codexMessage
}

type codexMessage struct {
	threadID  string
	turnID    string
	phase     string
	streamed  bool
	completed bool
}

// InitialCodexProjection opens projection state for one root thread.
func InitialCodexProjection(rootThreadID string) *CodexProjectionState {
	return &CodexProjectionState{
		RootThreadID: rootThreadID,
		retries:      map[string]int{},
		messages:     map[string]codexMessage{},
	}
}

var codexToolItemTypes = map[string]bool{
	"commandExecution": true, "fileChange": true, "mcpToolCall": true,
	"webSearch": true, "sleep": true, "collabAgentToolCall": true,
}

// FoldNotification maps one Codex app-server notification to a frame body.
func (p *CodexProjectionState) FoldNotification(method string, raw json.RawMessage) FrameBody {
	params := decodeParams(raw)
	reported := asString(params["threadId"])
	if method == "thread/started" {
		if id := asString(asMap(params["thread"])["id"]); id != "" {
			reported = id
		}
	}
	threadID := reported
	if threadID == "" {
		threadID = p.RootThreadID
	}
	events := p.messageEvents(threadID, method, params)
	events = append(events, p.viewEvents(threadID, method, params)...)
	body := FrameBody{Type: method, Native: rawCopy(raw), Events: events}
	if body.Events == nil {
		body.Events = []EventBody{}
	}
	if method == "error" {
		if detail := codexErrorDetail(params); detail != "" {
			p.lastErrorDetail = detail
		}
		if willRetry, _ := params["willRetry"].(bool); willRetry {
			p.retries[threadID]++
		}
	}
	if method == "turn/completed" {
		delete(p.retries, threadID)
		if threadID == p.RootThreadID {
			p.lastErrorDetail = ""
		}
	}
	return body
}

func codexErrorDetail(params map[string]any) string {
	errorObj := asMap(params["error"])
	message := asString(errorObj["message"])
	details := asString(errorObj["additionalDetails"])
	if message == "" {
		return details
	}
	if details == "" {
		return message
	}
	return message + ": " + details
}

func (p *CodexProjectionState) messageEvents(threadID, method string, params map[string]any) []EventBody {
	turnID := asString(params["turnId"])
	if method == "turn/completed" {
		ended := asString(asMap(params["turn"])["id"])
		for key, value := range p.messages {
			if value.threadID == threadID && (value.turnID == ended || value.turnID == "") {
				delete(p.messages, key)
			}
		}
		return nil
	}
	item := asMap(params["item"])
	delta := method == "item/agentMessage/delta"
	lifecycle := (method == "item/started" || method == "item/completed") && asString(item["type"]) == "agentMessage"
	if !delta && !lifecycle {
		return nil
	}
	messageID := asString(params["itemId"])
	if !delta {
		messageID = asString(item["id"])
	}
	key := ""
	if messageID != "" {
		key = fmt.Sprintf("%s\x00%s\x00%s", threadID, turnID, messageID)
	}
	known, hasKnown := p.messages[key]
	phase := ""
	if delta {
		phase = known.phase
	} else if item != nil {
		phase = asString(item["phase"])
	}
	var events []EventBody
	var text string
	hasText := false
	if delta {
		text = asString(params["delta"])
		hasText = true
	} else if method == "item/completed" && !known.streamed && !known.completed && item != nil {
		if t := codexMessageText(item); t != "" {
			text, hasText = t, true
		}
	}
	if hasText && (delta || text != "") {
		events = append(events, EventBody{Kind: "text_delta", Text: text, MessageID: messageID, Phase: phase})
	} else if method == "item/completed" && known.streamed && !known.completed && phase != "" && phase != known.phase {
		events = append(events, EventBody{Kind: "text_delta", Text: "", MessageID: messageID, Phase: phase})
	}
	if key != "" {
		next := codexMessage{threadID: threadID, turnID: turnID, phase: phase}
		if hasKnown {
			next.streamed = known.streamed
			next.completed = known.completed
		}
		if delta && text != "" {
			next.streamed = true
		}
		if method == "item/completed" {
			next.completed = true
		}
		p.messages[key] = next
	}
	return events
}

func (p *CodexProjectionState) viewEvents(threadID, method string, params map[string]any) []EventBody {
	switch method {
	case "error":
		willRetry, _ := params["willRetry"].(bool)
		if !willRetry {
			return nil
		}
		event := EventBody{Kind: "retry", Attempt: new(p.retries[threadID] + 1)}
		if reason := codexErrorDetail(params); reason != "" {
			event.Reason = reason
		}
		return []EventBody{event}
	case "mcpServer/startupStatus/updated":
		name := asString(params["name"])
		if name == "" || asString(params["threadId"]) == "" {
			return nil
		}
		switch asString(params["status"]) {
		case "starting":
			return []EventBody{{Kind: "mcp_server_startup", Server: name, Status: "pending"}}
		case "ready", "failed", "cancelled":
			return []EventBody{{Kind: "mcp_server_startup", Server: name, Status: asString(params["status"])}}
		}
	case "thread/started":
		thread := asMap(params["thread"])
		if threadID == p.RootThreadID || asString(thread["id"]) != threadID {
			return nil
		}
		return codexModelAndEffort(thread["model"], thread["reasoningEffort"], false)
	case "thread/settings/updated":
		settings := asMap(params["threadSettings"])
		var events []EventBody
		if tier := asString(settings["serviceTier"]); tier != "" {
			events = append(events, EventBody{Kind: "service_tier", ServiceTier: tier})
		}
		return append(events, codexModelAndEffort(settings["model"], settings["effort"], true)...)
	case "turn/started":
		return []EventBody{{Kind: "turn_active"}}
	case "item/commandExecution/outputDelta":
		itemID := asString(params["itemId"])
		if itemID == "" {
			return nil
		}
		return []EventBody{{Kind: "tool_call_progress", CallID: itemID, OutputDelta: asString(params["delta"])}}
	case "rawResponseItem/completed":
		if content := codexReasoningContent(asMap(params["item"])); content != nil {
			return []EventBody{{Kind: "reasoning", Content: marshalRaw(content)}}
		}
	case "item/started", "item/completed":
		item := asMap(params["item"])
		if item == nil {
			return nil
		}
		if asString(item["type"]) == "contextCompaction" {
			if method == "item/started" {
				return []EventBody{{Kind: "compaction_started"}}
			}
			return []EventBody{{Kind: "compaction_ended", Outcome: marshalRaw("completed")}}
		}
		return codexToolViews(method, item)
	case "turn/completed":
		turn := asMap(params["turn"])
		outcome := p.turnOutcome(turn)
		return []EventBody{{Kind: "turn_ended", Outcome: marshalRaw(outcome)}}
	case "thread/tokenUsage/updated":
		if usage := codexTokenUsage(params); usage != nil {
			return []EventBody{{Kind: "usage", Usage: usage}}
		}
	}
	return nil
}

func (p *CodexProjectionState) turnOutcome(turn map[string]any) TurnOutcome {
	status := asString(turn["status"])
	switch status {
	case "interrupted":
		return TurnOutcome{Kind: "aborted"}
	case "completed":
		return TurnOutcome{Kind: "completed"}
	}
	word := status
	if word == "" {
		word = "unknown"
	}
	reason := word
	if msg := asString(asMap(turn["error"])["message"]); msg != "" {
		reason = msg
	} else if p.lastErrorDetail != "" {
		reason = word + ": " + p.lastErrorDetail
	}
	return TurnOutcome{Kind: "failed", Reason: reason}
}

func codexModelAndEffort(model, effort any, clearOnNull bool) []EventBody {
	var events []EventBody
	if s, ok := model.(string); ok && s != "" {
		events = append(events, EventBody{Kind: "model", Model: s})
	}
	switch v := effort.(type) {
	case string:
		if v != "" {
			events = append(events, EventBody{Kind: "effort", Effort: marshalRaw(v)})
		}
	case nil:
		if clearOnNull {
			events = append(events, EventBody{Kind: "effort", Effort: json.RawMessage("null")})
		}
	}
	return events
}

func codexItemInput(item map[string]any) string {
	switch asString(item["type"]) {
	case "commandExecution":
		return asString(item["command"])
	case "fileChange":
		if changes, ok := item["changes"]; ok {
			return string(marshalRaw(changes))
		}
	case "mcpToolCall":
		if args, ok := item["arguments"]; ok {
			return string(marshalRaw(args))
		}
	case "collabAgentToolCall":
		if item["tool"] != nil || item["prompt"] != nil {
			return string(marshalRaw(map[string]any{"tool": item["tool"], "prompt": item["prompt"]}))
		}
	case "webSearch":
		return asString(item["query"])
	case "sleep":
		if n, ok := item["durationMs"]; ok {
			return string(marshalRaw(map[string]any{"durationMs": n}))
		}
	}
	return ""
}

func codexToolTextParts(value any) []map[string]any {
	list, ok := value.([]any)
	if !ok {
		return nil
	}
	var out []map[string]any
	for _, raw := range list {
		part := asMap(raw)
		if part == nil {
			continue
		}
		switch asString(part["type"]) {
		case "text":
			out = append(out, map[string]any{"type": "text", "text": asString(part["text"])})
		case "image":
			out = append(out, map[string]any{"type": "image", "mediaType": asString(part["mimeType"]), "data": asString(part["data"])})
		default:
			out = append(out, map[string]any{"type": "other", "value": part})
		}
	}
	return out
}

func codexToolContent(item map[string]any) []map[string]any {
	switch asString(item["type"]) {
	case "commandExecution":
		if out := asString(item["aggregatedOutput"]); out != "" {
			return []map[string]any{{"type": "text", "text": out}}
		}
		if st := asString(item["status"]); st != "" {
			return []map[string]any{{"type": "text", "text": st}}
		}
	case "fileChange":
		if st := asString(item["status"]); st != "" {
			return []map[string]any{{"type": "text", "text": st}}
		}
	case "mcpToolCall":
		if errObj := asMap(item["error"]); errObj != nil {
			if msg := asString(errObj["message"]); msg != "" {
				return []map[string]any{{"type": "text", "text": "error: " + msg}}
			}
		}
		if result := asMap(item["result"]); result != nil {
			if parts := codexToolTextParts(result["content"]); len(parts) > 0 {
				return parts
			}
			return []map[string]any{{"type": "other", "value": result}}
		}
	case "webSearch":
		if results, ok := item["results"]; ok {
			return []map[string]any{{"type": "other", "value": results}}
		}
	}
	return nil
}

func codexToolEnd(item map[string]any, itemID string) EventBody {
	event := EventBody{Kind: "tool_call_ended", CallID: itemID}
	if content := codexToolContent(item); len(content) > 0 {
		event.Content = marshalRaw(content)
	}
	switch asString(item["status"]) {
	case "completed":
		event.Result = "ok"
	case "failed":
		event.Result = "failed"
	}
	if asString(item["type"]) == "commandExecution" {
		if raw, ok := item["exitCode"]; ok {
			event.ExitCode = marshalRaw(raw)
		}
	}
	return event
}

func codexToolViews(method string, item map[string]any) []EventBody {
	itemType := asString(item["type"])
	if item == nil || !codexToolItemTypes[itemType] {
		return nil
	}
	itemID := asString(item["id"])
	if itemID == "" {
		itemID = "unknown"
	}
	if method == "item/started" {
		event := EventBody{Kind: "tool_call_started", CallID: itemID, Tool: itemType}
		if input := codexItemInput(item); input != "" {
			event.Input = input
		}
		if itemType == "mcpToolCall" {
			event.Server = asString(item["server"])
			event.ToolName = asString(item["tool"])
		}
		return []EventBody{event}
	}
	return []EventBody{codexToolEnd(item, itemID)}
}

func codexReasoningContent(item map[string]any) *ReasoningContent {
	if asString(item["type"]) != "reasoning" {
		return nil
	}
	texts := func(value any) []string {
		list, ok := value.([]any)
		if !ok {
			return nil
		}
		var out []string
		for _, part := range list {
			if text := asString(asMap(part)["text"]); text != "" {
				out = append(out, text)
			}
		}
		return out
	}
	parts := append(texts(item["summary"]), texts(item["content"])...)
	if len(parts) > 0 {
		return &ReasoningContent{Kind: "text", Text: strings.Join(parts, "\n")}
	}
	if asString(item["encrypted_content"]) != "" {
		return &ReasoningContent{Kind: "redacted"}
	}
	return &ReasoningContent{Kind: "empty"}
}

func codexTokenUsage(params map[string]any) *UsageReport {
	tokenUsage := asMap(params["tokenUsage"])
	total := asMap(tokenUsage["total"])
	if total == nil {
		return nil
	}
	input, okIn := total["inputTokens"].(float64)
	output, okOut := total["outputTokens"].(float64)
	if !okIn || !okOut {
		return nil
	}
	tokens := &TokenTotals{Input: int64(input), Output: int64(output)}
	if n, ok := total["cachedInputTokens"].(float64); ok {
		tokens.CacheRead = new(int64(n))
	}
	if n, ok := total["cacheWriteInputTokens"].(float64); ok {
		tokens.CacheWrite = new(int64(n))
	}
	if n, ok := total["reasoningOutputTokens"].(float64); ok {
		tokens.Reasoning = new(int64(n))
	}
	report := &UsageReport{Tokens: tokens}
	if last := asMap(tokenUsage["last"]); last != nil {
		li, okIn := last["inputTokens"].(float64)
		lo, okOut := last["outputTokens"].(float64)
		if okIn && okOut {
			context := &ContextUsage{}
			if window, ok := params["modelContextWindow"].(float64); ok {
				context.ContextWindow = new(int64(window))
				context.Tokens = new(int64(li + lo))
			}
			if context.ContextWindow != nil {
				report.Context = context
			}
		}
	}
	return report
}

func codexMessageText(item map[string]any) string {
	if text := asString(item["text"]); text != "" {
		return text
	}
	if parts, ok := item["content"].([]any); ok {
		var b strings.Builder
		for _, entry := range parts {
			part := asMap(entry)
			kind := asString(part["type"])
			if kind == "text" || kind == "outputText" {
				b.WriteString(asString(part["text"]))
			}
		}
		if b.Len() > 0 {
			return b.String()
		}
	}
	return ""
}

func decodeParams(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func marshalRaw(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

func rawCopy(b json.RawMessage) json.RawMessage {
	if b == nil {
		return nil
	}
	return append(json.RawMessage(nil), b...)
}
