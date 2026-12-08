package engine

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
)

func TestUserGetsAcpHandoffWithLongAnswerBeforeAnUnansweredInput(t *testing.T) {
	t.Parallel()
	h := AcpHistory{view: durable.ContextView{
		Entries: []durable.EntryRecord{{Kind: "dex.user"}, {Kind: "pi.assistant"}, {Kind: "dex.user"}},
		Contributions: [][]ai.Message{
			{ai.UserMessage{Content: ai.UserText("First question " + strings.Repeat("字", 12000))}},
			{ai.AssistantMessage{Content: []ai.AssistantContentBlock{ai.TextContent{Text: "First answer " + strings.Repeat("答", 12000)}}}},
			{ai.UserMessage{Content: ai.UserText("Unanswered follow-up")}},
		},
	}}
	current := strings.Repeat("続", 24000)
	prompt := h.Prompt(AcpRequest{EntryKind: "dex.user", Text: current})
	history, ok := strings.CutSuffix(prompt, acpHandoffInput+current)
	if !ok || len(prompt)-len(current) > 64<<10 || !utf8.ValidString(prompt) {
		t.Fatal("the handoff must be valid UTF-8 and fit the budget without cutting the current input")
	}
	question := strings.Index(history, "User: First question")
	answer := strings.Index(history, "Assistant: First answer")
	unanswered := strings.Index(history, "User: Unanswered follow-up\n")
	if question < 0 || answer <= question || unanswered <= answer || !strings.Contains(history, "bytes of earlier context omitted.") {
		t.Fatal("the handoff must keep the latest question and answer excerpts before the unanswered input")
	}
}
