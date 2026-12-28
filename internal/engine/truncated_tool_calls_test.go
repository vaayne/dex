package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
)

func TestAnswerTextIncludesLengthNotice(t *testing.T) {
	t.Parallel()
	call := ai.ToolCall{ID: "c1", Name: "bash", Arguments: map[string]any{}}
	message := func(text string, reason ai.StopReason, content ...ai.AssistantContentBlock) ai.AssistantMessage {
		if len(content) == 0 && text != "" {
			content = []ai.AssistantContentBlock{ai.TextContent{Text: text}}
		}
		return ai.AssistantMessage{Content: content, StopReason: reason}
	}
	for _, tc := range []struct {
		name, want string
		messages   []ai.Message
	}{
		{"empty", "Output reached the token limit and was truncated.", []ai.Message{message("", ai.StopReasonLength)}},
		{"whitespace", "Output reached the token limit and was truncated.", []ai.Message{message("\n", ai.StopReasonLength)}},
		{"text", "hello\n\nOutput reached the token limit and was truncated.", []ai.Message{message("hello", ai.StopReasonLength)}},
		{"multiple", "firstsecond\n\nOutput reached the token limit and was truncated.", []ai.Message{message("first", ai.StopReasonStop), message("second", ai.StopReasonLength)}},
		{"tool", "Output reached the token limit and was truncated (1 tool call was not executed).", []ai.Message{message("", ai.StopReasonLength, call)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := answerText(tc.messages); got != tc.want {
				t.Fatalf("answerText = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRewriteTruncatedToolResults(t *testing.T) {
	t.Parallel()
	call := ai.ToolCall{ID: "c1", Name: "bash"}
	for _, reason := range []ai.StopReason{ai.StopReasonLength, ai.StopReasonToolUse} {
		t.Run(string(reason), func(t *testing.T) {
			msgs := harness.OrderToolResults([]ai.Message{ai.AssistantMessage{StopReason: reason, Content: []ai.AssistantContentBlock{call}}})
			got, _ := rewriteTruncatedToolResults(msgs)
			result := got[1].(ai.ToolResultMessage)
			original := msgs[1].(ai.ToolResultMessage)
			if !original.IsError || original.Details.(map[string]any)["reason"] != "missing_result" {
				t.Fatalf("original missing result = %#v", original)
			}
			if reason == ai.StopReasonLength {
				if result.IsError || result.Details.(map[string]any)["reason"] != "output_truncated" {
					t.Fatalf("truncated result = %#v", result)
				}
			} else if !result.IsError || result.Details.(map[string]any)["reason"] != "missing_result" {
				t.Fatalf("missing result = %#v", result)
			}
		})
	}
}

func TestTruncatedToolCallAcrossTurns(t *testing.T) {
	t.Parallel()
	// Given a complete tool call without text at the output limit.
	a := coreEngine(t, Config{})
	provider := aitest.NewProvider(aitest.Config{ProviderID: "faux", Models: []aitest.ModelDefinition{{ID: "limited"}}, TokensPerSecond: 10000})
	request := make(chan []ai.Message, 1)
	call := aitest.ToolCall("bash", map[string]any{"command": "echo hello"}, &aitest.ToolCallOptions{ID: "c1"})
	provider.SetResponses([]aitest.ResponseStep{
		aitest.AssistantMessage(call, aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonLength)}),
		aitest.ResponseFactory(func(_ context.Context, tc ai.TranscriptContext, _ ai.StreamOptions, _ *ai.Model) (ai.AssistantMessage, error) {
			request <- tc.Messages()
			return fakeText("continued"), nil
		}),
	})
	a.Catalog.Models.SetProvider(provider.Provider())
	ref := coreCreate(t, a, "alpha", coreOptions("limited"))
	// When the first turn ends, both the caller and the transcript show the notice.
	const notice = "Output reached the token limit and was truncated (1 tool call was not executed)."
	first := coreWait(t, coreSubmit(t, a, ref, "first", "run", "limited"))
	if first.Answer != notice {
		t.Errorf("first outcome = %+v", first)
	}
	history, err := a.History(t.Context(), ref, 1<<62, 100)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(history.Items); n < 2 || history.Items[n-2].Kind != "tool" || history.Items[n-2].ID != "c1" || history.Items[n-1].Kind != "error" || history.Items[n-1].Reason != notice {
		t.Errorf("history = %+v", history.Items)
	}
	// Then the next request explains why the tool did not run.
	second := coreWait(t, coreSubmit(t, a, ref, "second", "continue", "limited"))
	if second.Answer != "continued" {
		t.Fatalf("second outcome = %+v", second)
	}
	var results []ai.ToolResultMessage
	for _, msg := range <-request {
		if result, ok := msg.(ai.ToolResultMessage); ok {
			results = append(results, result)
		}
	}
	if len(results) != 1 || results[0].ToolCallID != "c1" {
		t.Fatalf("tool results = %+v", results)
	}
	result := results[0]
	details, _ := result.Details.(map[string]any)
	body := ai.ContentText(result.Content, "")
	if result.IsError || details["reason"] != "output_truncated" || !strings.Contains(body, "max_tokens output limit") || strings.Contains(body, "missing_result") {
		t.Fatalf("provider received %+v", result)
	}
}
