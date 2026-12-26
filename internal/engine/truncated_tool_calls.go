package engine

import (
	"context"
	"fmt"

	"github.com/vaayne/dex/internal/ai"
	"github.com/vaayne/dex/internal/durable"
	"github.com/vaayne/dex/internal/durable/harness"
)

func truncatedNotice(m ai.AssistantMessage) string {
	n := 0
	for _, block := range m.Content {
		if _, ok := block.(ai.ToolCall); ok {
			n++
		}
	}
	switch n {
	case 0:
		return "Output reached the token limit and was truncated."
	case 1:
		return "Output reached the token limit and was truncated (1 tool call was not executed)."
	default:
		return fmt.Sprintf("Output reached the token limit and was truncated (%d tool calls were not executed).", n)
	}
}

const truncatedToolResultText = "This tool call was not executed because the previous assistant response was truncated at the max_tokens output limit, not because the tool failed. Continue with a shorter response or fewer tool calls."

func rewriteTruncatedToolResults(messages []ai.Message) ([]ai.Message, bool) {
	var rewritten []ai.Message
	for i, message := range messages {
		assistant, ok := message.(ai.AssistantMessage)
		if !ok || assistant.StopReason != ai.StopReasonLength {
			continue
		}
		for _, block := range assistant.Content {
			call, ok := block.(ai.ToolCall)
			if !ok {
				continue
			}
			for j := i + 1; j < len(messages); j++ {
				if _, nextAssistant := messages[j].(ai.AssistantMessage); nextAssistant {
					break
				}
				result, isResult := messages[j].(ai.ToolResultMessage)
				if !isResult || result.ToolCallID != call.ID || !result.IsError {
					continue
				}
				details, detailsOK := result.Details.(map[string]any)
				if !detailsOK || details["reason"] != "missing_result" {
					continue
				}
				if rewritten == nil {
					rewritten = append([]ai.Message(nil), messages...)
				}
				result.IsError = false
				result.Details = map[string]any{"reason": "output_truncated"}
				result.Content = []ai.ToolResultMessageContent{ai.TextContent{Text: truncatedToolResultText}}
				rewritten[j] = result
			}
		}
	}
	if rewritten == nil {
		return messages, false
	}
	return rewritten, true
}

func truncatedToolCallsExtension() *durable.Extension {
	return &durable.Extension{Name: "dex-truncated-tool-calls", Hooks: []durable.HookRegistration{
		harness.Hook(harness.GenerationTask, &harness.GenerationHooks{
			BeforeRequest: func(_ context.Context, request harness.GenerationRequest, _ harness.HookAPI) (*harness.GenerationRequest, error) {
				messages, changed := rewriteTruncatedToolResults(request.Messages)
				if !changed {
					return nil, nil
				}
				return &harness.GenerationRequest{Messages: messages}, nil
			},
		}),
	}}
}
