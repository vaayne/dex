package oar

import (
	"encoding/json"
	"strings"
)

// AgyProjectionState is the ACP session/update projection state used by the
// Antigravity runtime (shared/acp/projection.ts).
type AgyProjectionState struct {
	tools map[string]*agyToolState
}

type agyToolState struct {
	callID string
	ended  bool
	input  string
	hasIn  bool
}

// NewAgyProjectionState creates per-session ACP projection state.
func NewAgyProjectionState() *AgyProjectionState {
	return &AgyProjectionState{tools: map[string]*agyToolState{}}
}

// ACPTextContent reads text out of an ACP ContentBlock / ToolCallContent value.
func ACPTextContent(value any) (string, bool) {
	content := asMap(value)
	if content != nil {
		if text, ok := content["text"].(string); ok {
			return text, true
		}
		if asString(content["type"]) == "content" {
			return ACPTextContent(content["content"])
		}
	}
	if list, ok := value.([]any); ok {
		var parts []string
		for _, item := range list {
			if text, ok := ACPTextContent(item); ok {
				parts = append(parts, text)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n"), true
		}
	}
	return "", false
}

func acpTruncate(s string) string {
	if len(s) > 10000 {
		return s[:10000] + "…"
	}
	return s
}

func acpInputDetail(value any) (string, bool) {
	if s, ok := value.(string); ok {
		return s, true
	}
	if value == nil {
		return "", false
	}
	b, err := json.Marshal(value)
	if err != nil {
		return "", false
	}
	return string(b), true
}

func acpOutputDetail(value any) string {
	if text, ok := ACPTextContent(value); ok {
		return acpTruncate(text)
	}
	if detail, ok := acpInputDetail(value); ok {
		return acpTruncate(detail)
	}
	return ""
}

func acpToolName(update map[string]any) string {
	if name := asString(update["name"]); name != "" {
		return name
	}
	if name := asString(update["toolName"]); name != "" {
		return name
	}
	if asString(update["sessionUpdate"]) == "tool_call" {
		if title := asString(update["title"]); title != "" {
			return title
		}
	}
	if kind := asString(update["kind"]); kind != "" {
		return kind
	}
	return "tool"
}

func acpRawOutputExitCode(raw any) (json.RawMessage, bool) {
	record := asMap(raw)
	if record == nil {
		return nil, false
	}
	value, ok := record["exit_code"]
	if !ok {
		value, ok = record["exitCode"]
	}
	if !ok {
		return nil, false
	}
	if n, ok := value.(float64); ok {
		return marshalRaw(int(n)), true
	}
	return json.RawMessage("null"), true
}

func acpToolContentParts(value any) []ToolOutputPart {
	list, ok := value.([]any)
	if !ok {
		return nil
	}
	var out []ToolOutputPart
	for _, item := range list {
		wrapper := asMap(item)
		content := item
		if wrapper != nil && asString(wrapper["type"]) == "content" {
			content = wrapper["content"]
		}
		part := asMap(content)
		if part == nil {
			continue
		}
		switch asString(part["type"]) {
		case "text":
			out = append(out, ToolOutputPart{Type: "text", Text: acpTruncate(asString(part["text"]))})
		case "image":
			out = append(out, ToolOutputPart{Type: "image", MediaType: asString(part["mimeType"]), Data: asString(part["data"])})
		default:
			out = append(out, ToolOutputPart{Type: "other", Value: marshalRaw(part)})
		}
	}
	return out
}

func (s *AgyProjectionState) projectTool(update map[string]any) []EventBody {
	callID := asString(update["toolCallId"])
	if callID == "" {
		return []EventBody{}
	}
	var events []EventBody
	tool := s.tools[callID]
	opening := tool == nil
	if tool == nil {
		input, hasInput := acpInputDetail(update["rawInput"])
		tool = &agyToolState{callID: callID, input: input, hasIn: hasInput}
		s.tools[callID] = tool
		event := EventBody{Kind: "tool_call_started", CallID: callID, Tool: acpToolName(update)}
		if hasInput {
			event.Input = input
		}
		events = append(events, event)
	} else if !tool.ended {
		if input, ok := acpInputDetail(update["rawInput"]); ok && (!tool.hasIn || input != tool.input) {
			tool.input = input
			tool.hasIn = true
			events = append(events, EventBody{Kind: "tool_call_input", CallID: callID, Input: input})
		}
	}
	status := asString(update["status"])
	terminal := status == "completed" || status == "failed" || status == "cancelled"
	if !tool.ended && !terminal && !opening && update["rawOutput"] != nil {
		if output := acpOutputDetail(update["rawOutput"]); output != "" {
			events = append(events, EventBody{Kind: "tool_call_progress", CallID: callID, Output: output})
		}
	}
	if !tool.ended && terminal {
		tool.ended = true
		event := EventBody{Kind: "tool_call_ended", CallID: callID}
		content := acpToolContentParts(update["content"])
		if content == nil {
			content = acpToolContentParts(update["rawOutput"])
		}
		if content != nil {
			event.Content = marshalRaw(content)
		}
		switch status {
		case "completed":
			event.Result = "ok"
		case "failed":
			event.Result = "failed"
		}
		if exitCode, ok := acpRawOutputExitCode(update["rawOutput"]); ok {
			event.ExitCode = exitCode
		}
		events = append(events, event)
	}
	return events
}

func acpReportedModel(frame map[string]any) string {
	if frame == nil {
		return ""
	}
	if options, ok := frame["configOptions"].([]any); ok {
		for _, raw := range options {
			option := asMap(raw)
			if asString(option["id"]) == "model" {
				if value := asString(option["currentValue"]); value != "" {
					return value
				}
			}
		}
	}
	if models := asMap(frame["models"]); models != nil {
		if current := asString(models["currentModelId"]); current != "" {
			return current
		}
	}
	if meta := asMap(frame["_meta"]); meta != nil {
		if model := asString(meta["model"]); model != "" {
			return model
		}
	}
	return ""
}

func acpEffortEvents(frame map[string]any) []EventBody {
	if frame == nil {
		return nil
	}
	options, _ := frame["configOptions"].([]any)
	hasOptions := len(options) > 0
	for _, raw := range options {
		option := asMap(raw)
		if asString(option["category"]) == "thought_level" {
			if value := asString(option["currentValue"]); value != "" {
				return []EventBody{{Kind: "effort", Effort: rawJSONString(value)}}
			}
		}
	}
	if hasOptions {
		return []EventBody{{Kind: "effort", Effort: json.RawMessage("null")}}
	}
	return nil
}

// ProjectSessionUpdate maps one ACP session/update payload to oar events.
func (s *AgyProjectionState) ProjectSessionUpdate(update map[string]any) []EventBody {
	if update == nil {
		return []EventBody{}
	}
	events := []EventBody{}
	switch asString(update["sessionUpdate"]) {
	case "usage_update":
		context := &ContextUsage{}
		used, hasUsed := update["used"].(float64)
		size, hasSize := update["size"].(float64)
		if !hasUsed && !hasSize {
			break
		}
		if hasUsed {
			v := int64(used)
			context.Tokens = &v
		}
		if hasSize {
			v := int64(size)
			context.ContextWindow = &v
		}
		if hasUsed && hasSize && size != 0 {
			pct := float64(int64(used/size*100 + 0.5))
			context.Percent = &pct
		}
		events = append(events, EventBody{Kind: "usage", Usage: &UsageReport{Context: context}})
	case "agent_message_chunk":
		if text, ok := ACPTextContent(update["content"]); ok && text != "" {
			events = append(events, EventBody{Kind: "text_delta", Text: text})
		}
	case "agent_thought_chunk":
		content := ReasoningContent{Kind: "redacted"}
		if text, ok := ACPTextContent(update["content"]); ok {
			if text == "" {
				content = ReasoningContent{Kind: "empty"}
			} else {
				content = ReasoningContent{Kind: "text", Text: text}
			}
		}
		events = append(events, EventBody{Kind: "reasoning", Content: marshalRaw(content)})
	case "tool_call", "tool_call_update":
		events = append(events, s.projectTool(update)...)
	}
	if model := acpReportedModel(update); model != "" {
		events = append(events, EventBody{Kind: "model", Model: model})
	}
	events = append(events, acpEffortEvents(update)...)
	return events
}

// AgyPromptOutcome maps an ACP prompt response stopReason to a TurnOutcome.
func AgyPromptOutcome(stopReason string) TurnOutcome {
	switch stopReason {
	case "cancelled":
		return TurnOutcome{Kind: "aborted"}
	case "refusal":
		return TurnOutcome{Kind: "failed", Failure: FailureModelRefused, Reason: "refusal"}
	}
	return TurnOutcome{Kind: "completed"}
}

// FoldSessionUpdate records one ACP update as a frame and returns it.
func (s *Session) FoldSessionUpdate(update json.RawMessage, state *AgyProjectionState) Frame {
	params := decodeParams(update)
	typeName := asString(params["sessionUpdate"])
	if typeName == "" {
		typeName = "session/update"
	}
	return s.AppendFrame("", typeName, update, state.ProjectSessionUpdate(params)...)
}

// FoldCodexNotification records one Codex app-server notification as a frame.
func (s *Session) FoldCodexNotification(method string, params json.RawMessage, state *CodexProjectionState) Frame {
	body := state.FoldNotification(method, params)
	return s.AppendFrame("", body.Type, body.Native, body.Events...)
}
