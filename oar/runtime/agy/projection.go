package agy

import (
	"encoding/json"
	"strings"

	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/internal/jsonx"
	"github.com/vaayne/dex/oar/session"
)

// ProjectionState is the ACP session/update projection state used by the
// Antigravity runtime (shared/acp/projection.ts).
type ProjectionState struct {
	tools map[string]*agyToolState
}

type agyToolState struct {
	callID string
	ended  bool
	input  string
	hasIn  bool
}

// NewProjectionState creates per-session ACP projection state.
func NewProjectionState() *ProjectionState {
	return &ProjectionState{tools: map[string]*agyToolState{}}
}

// ACPTextContent reads text out of an ACP ContentBlock / ToolCallContent value.
func ACPTextContent(value any) (string, bool) {
	content := jsonx.Map(value)
	if content != nil {
		if text, ok := content["text"].(string); ok {
			return text, true
		}
		if jsonx.String(content["type"]) == "content" {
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
	if name := jsonx.String(update["name"]); name != "" {
		return name
	}
	if name := jsonx.String(update["toolName"]); name != "" {
		return name
	}
	if jsonx.String(update["sessionUpdate"]) == "tool_call" {
		if title := jsonx.String(update["title"]); title != "" {
			return title
		}
	}
	if kind := jsonx.String(update["kind"]); kind != "" {
		return kind
	}
	return "tool"
}

func acpRawOutputExitCode(raw any) (json.RawMessage, bool) {
	record := jsonx.Map(raw)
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
		return jsonx.Marshal(int(n)), true
	}
	return json.RawMessage("null"), true
}

func acpToolContentParts(value any) []contract.ToolOutputPart {
	list, ok := value.([]any)
	if !ok {
		return nil
	}
	var out []contract.ToolOutputPart
	for _, item := range list {
		wrapper := jsonx.Map(item)
		content := item
		if wrapper != nil && jsonx.String(wrapper["type"]) == "content" {
			content = wrapper["content"]
		}
		part := jsonx.Map(content)
		if part == nil {
			continue
		}
		switch jsonx.String(part["type"]) {
		case "text":
			out = append(out, contract.ToolOutputPart{Type: "text", Text: acpTruncate(jsonx.String(part["text"]))})
		case "image":
			out = append(out, contract.ToolOutputPart{Type: "image", MediaType: jsonx.String(part["mimeType"]), Data: jsonx.String(part["data"])})
		default:
			out = append(out, contract.ToolOutputPart{Type: "other", Value: jsonx.Marshal(part)})
		}
	}
	return out
}

func (s *ProjectionState) projectTool(update map[string]any) []contract.EventBody {
	callID := jsonx.String(update["toolCallId"])
	if callID == "" {
		return []contract.EventBody{}
	}
	var events []contract.EventBody
	tool := s.tools[callID]
	opening := tool == nil
	if tool == nil {
		input, hasInput := acpInputDetail(update["rawInput"])
		tool = &agyToolState{callID: callID, input: input, hasIn: hasInput}
		s.tools[callID] = tool
		event := contract.EventBody{Kind: "tool_call_started", CallID: callID, Tool: acpToolName(update)}
		if hasInput {
			event.Input = input
		}
		events = append(events, event)
	} else if !tool.ended {
		if input, ok := acpInputDetail(update["rawInput"]); ok && (!tool.hasIn || input != tool.input) {
			tool.input = input
			tool.hasIn = true
			events = append(events, contract.EventBody{Kind: "tool_call_input", CallID: callID, Input: input})
		}
	}
	status := jsonx.String(update["status"])
	terminal := status == "completed" || status == "failed" || status == "cancelled"
	if !tool.ended && !terminal && !opening && update["rawOutput"] != nil {
		if output := acpOutputDetail(update["rawOutput"]); output != "" {
			events = append(events, contract.EventBody{Kind: "tool_call_progress", CallID: callID, Output: output})
		}
	}
	if !tool.ended && terminal {
		tool.ended = true
		event := contract.EventBody{Kind: "tool_call_ended", CallID: callID}
		content := acpToolContentParts(update["content"])
		if content == nil {
			content = acpToolContentParts(update["rawOutput"])
		}
		if content != nil {
			event.Content = jsonx.Marshal(content)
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
			option := jsonx.Map(raw)
			if jsonx.String(option["id"]) == "model" {
				if value := jsonx.String(option["currentValue"]); value != "" {
					return value
				}
			}
		}
	}
	if models := jsonx.Map(frame["models"]); models != nil {
		if current := jsonx.String(models["currentModelId"]); current != "" {
			return current
		}
	}
	if meta := jsonx.Map(frame["_meta"]); meta != nil {
		if model := jsonx.String(meta["model"]); model != "" {
			return model
		}
	}
	return ""
}

func acpEffortEvents(frame map[string]any) []contract.EventBody {
	if frame == nil {
		return nil
	}
	options, _ := frame["configOptions"].([]any)
	hasOptions := len(options) > 0
	for _, raw := range options {
		option := jsonx.Map(raw)
		if jsonx.String(option["category"]) == "thought_level" {
			if value := jsonx.String(option["currentValue"]); value != "" {
				return []contract.EventBody{{Kind: "effort", Effort: rawJSONString(value)}}
			}
		}
	}
	if hasOptions {
		return []contract.EventBody{{Kind: "effort", Effort: json.RawMessage("null")}}
	}
	return nil
}

// ProjectSessionUpdate maps one ACP session/update payload to oar events.
func (s *ProjectionState) ProjectSessionUpdate(update map[string]any) []contract.EventBody {
	if update == nil {
		return []contract.EventBody{}
	}
	events := []contract.EventBody{}
	switch jsonx.String(update["sessionUpdate"]) {
	case "usage_update":
		context := &contract.ContextUsage{}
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
		events = append(events, contract.EventBody{Kind: "usage", Usage: &contract.UsageReport{Context: context}})
	case "agent_message_chunk":
		if text, ok := ACPTextContent(update["content"]); ok && text != "" {
			events = append(events, contract.EventBody{Kind: "text_delta", Text: text})
		}
	case "agent_thought_chunk":
		content := contract.ReasoningContent{Kind: "redacted"}
		if text, ok := ACPTextContent(update["content"]); ok {
			if text == "" {
				content = contract.ReasoningContent{Kind: "empty"}
			} else {
				content = contract.ReasoningContent{Kind: "text", Text: text}
			}
		}
		events = append(events, contract.EventBody{Kind: "reasoning", Content: jsonx.Marshal(content)})
	case "tool_call", "tool_call_update":
		events = append(events, s.projectTool(update)...)
	}
	if model := acpReportedModel(update); model != "" {
		events = append(events, contract.EventBody{Kind: "model", Model: model})
	}
	events = append(events, acpEffortEvents(update)...)
	return events
}

// AgyPromptOutcome maps an ACP prompt response stopReason to a TurnOutcome.
func rawJSONString(s string) json.RawMessage { return jsonx.Marshal(s) }

func PromptOutcome(stopReason string) contract.TurnOutcome {
	switch stopReason {
	case "cancelled":
		return contract.TurnOutcome{Kind: "aborted"}
	case "refusal":
		return contract.TurnOutcome{Kind: "failed", Failure: contract.FailureModelRefused, Reason: "refusal"}
	}
	return contract.TurnOutcome{Kind: "completed"}
}

// FoldSessionUpdate records one ACP update as a frame and returns it.
func FoldSessionUpdate(s *session.Session, update json.RawMessage, state *ProjectionState) contract.Frame {
	params := jsonx.DecodeParams(update)
	typeName := jsonx.String(params["sessionUpdate"])
	if typeName == "" {
		typeName = "session/update"
	}
	return s.AppendFrame("", typeName, update, state.ProjectSessionUpdate(params)...)
}
