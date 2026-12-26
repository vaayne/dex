package engine

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/vaayne/dex/internal/ai"
	"github.com/vaayne/dex/internal/durable"
)

func TestUserGetsCLIHandoffWithLongAnswerBeforeAnUnansweredInput(t *testing.T) {
	t.Parallel()
	h := CLIHistory{view: durable.ContextView{
		Entries: []durable.EntryRecord{{Kind: "dex.user"}, {Kind: "pi.assistant"}, {Kind: "dex.user"}},
		Contributions: [][]ai.Message{
			{ai.UserMessage{Content: ai.UserText("First question " + strings.Repeat("字", 12000))}},
			{ai.AssistantMessage{Content: []ai.AssistantContentBlock{ai.TextContent{Text: "First answer " + strings.Repeat("答", 12000)}}}},
			{ai.UserMessage{Content: ai.UserText("Unanswered follow-up")}},
		},
	}}
	current := strings.Repeat("続", 24000)
	prompt := h.Prompt(CLIRequest{EntryKind: "dex.user", Text: current})
	history, ok := strings.CutSuffix(prompt, cliHandoffInput+current)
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

func TestUserGetsOnlyCurrentDeliveryBriefInCLIHandoff(t *testing.T) {
	t.Parallel()
	// Given a delivery input with no attachments or model suffix.
	bots := coreEngine(t, Config{DataDir: t.TempDir()})
	ref := coreCreate(t, bots, "alpha", coreOptions("echo"))
	sub, err := bots.Submit(t.Context(), ref, Input{RequestID: "first", Kind: "message", Origin: "web", Content: "question", TaskContext: "old brief", Options: coreOptions("echo")})
	if err != nil {
		t.Fatal(err)
	}
	if out := coreWait(t, sub); out.Status != "done" {
		t.Fatal(out)
	}
	// When a CLI session starts with a new brief.
	h, err := bots.CLIHistory(t.Context(), ref, 0)
	if err != nil {
		t.Fatal(err)
	}
	prompt := h.Prompt(CLIRequest{EntryKind: "dex.user", Text: "Dex Task: new brief\n\nnext"})
	// Then the previous user input contains only the original message.
	if !strings.Contains(prompt, "User: question\n") || !strings.HasSuffix(prompt, "Dex Task: new brief\n\nnext") {
		t.Fatal(prompt)
	}
}
