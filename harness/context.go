package harness

import (
	"slices"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

// deriveContext consumes the visible range from the active head through the
// requested tail. A compaction marker can follow some of the retained entries.
func deriveContext(head *durable.EntryRecord, entries []durable.EntryRecord) durable.ContextView {
	active := entries
	if head != nil {
		active = []durable.EntryRecord{*head}
		for _, entry := range entries {
			if entry.Head == nil {
				active = append(active, entry)
			}
		}
	}
	var baseline *durable.EntryID
	for _, entry := range active {
		if head != nil && entry.ID <= head.ID {
			continue
		}
		if entry.Kind == "pi.system" {
			baseline = new(entry.ID)
			break
		}
		if head == nil && slices.ContainsFunc(entry.Model, isSystem) {
			break
		}
	}

	view := durable.ContextView{
		Head: head, Entries: active, Contributions: make([][]ai.Message, 0, len(active)),
	}
	var messages []ai.Message
	foundSystem, firstSystemIsBaseline := false, false
	for _, entry := range active {
		contribution := make([]ai.Message, 0, len(entry.Model))
		for _, message := range entry.Model {
			if assistant, ok := message.(ai.AssistantMessage); ok {
				if assistant.StopReason == ai.StopReasonAborted || assistant.StopReason == ai.StopReasonError || assistant.StopReason == "deferred" {
					continue
				}
			}
			if !foundSystem && message.MessageRole() == "system" {
				foundSystem = true
				firstSystemIsBaseline = baseline != nil && *baseline == entry.ID
			}
			contribution = append(contribution, message)
		}
		view.Contributions = append(view.Contributions, contribution)
		messages = append(messages, contribution...)
	}
	view.Messages = OrderToolResults(messages)
	first := slices.IndexFunc(view.Messages, isSystem)
	if first > 0 && (firstSystemIsBaseline || !slices.ContainsFunc(view.Messages[:first], nonUser)) {
		system := view.Messages[first]
		copy(view.Messages[1:first+1], view.Messages[:first])
		view.Messages[0] = system
	}
	return view
}

func isSystem(message ai.Message) bool { return message.MessageRole() == "system" }
func nonUser(message ai.Message) bool  { return message.MessageRole() != "user" }

// OrderToolResults moves each result directly behind its assistant and orders
// results by call. A result cannot be taken from a subsequent assistant turn.
func OrderToolResults(messages []ai.Message) []ai.Message {
	ordered := make([]ai.Message, 0, len(messages))
	for index, message := range messages {
		if message.MessageRole() == "toolResult" {
			continue
		}
		ordered = append(ordered, message)
		assistant, ok := message.(ai.AssistantMessage)
		if !ok {
			continue
		}
		var calls []ai.ToolCall
		for _, block := range assistant.Content {
			if call, ok := block.(ai.ToolCall); ok {
				calls = append(calls, call)
			}
		}
		if len(calls) == 0 {
			continue
		}
		results := make(map[string]ai.ToolResultMessage)
		for _, next := range messages[index+1:] {
			if next.MessageRole() == "assistant" {
				break
			}
			if result, ok := next.(ai.ToolResultMessage); ok {
				if _, exists := results[result.ToolCallID]; !exists {
					results[result.ToolCallID] = result
				}
			}
		}
		for _, call := range calls {
			result, ok := results[call.ID]
			if !ok {
				result = ai.ToolResultMessage{
					ToolCallID: call.ID, ToolName: call.Name, Timestamp: assistant.Timestamp, IsError: true,
					Content: []ai.ToolResultMessageContent{
						ai.TextContent{Text: "Tool result unavailable: history ends before this call completed."},
					},
					Details: map[string]any{"reason": "missing_result"},
				}
			}
			ordered = append(ordered, result)
		}
	}
	return ordered
}
