package engine

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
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

func TestUserCLIBindingStatusMatchesCLIHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	bots := coreEngine(t, Config{DataDir: t.TempDir()})
	ref := coreCreate(t, bots, "alpha", coreOptions("echo"))
	conv, err := bots.conversation(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}

	assertParity := func(label string, seenInput int64, needWorkdir bool) {
		t.Helper()
		hist, err := bots.CLIHistory(ctx, ref, 0)
		if err != nil {
			t.Fatalf("%s CLIHistory: %v", label, err)
		}
		_, wantResumable := hist.Since(seenInput)
		wantWorkdir := hist.LastWorkdir()
		wantHasContext := hist.HasContext()

		got, err := bots.CLIBindingStatus(ctx, ref, seenInput, needWorkdir)
		if err != nil {
			t.Fatalf("%s CLIBindingStatus: %v", label, err)
		}
		if got.Resumable != wantResumable {
			t.Fatalf("%s resumable = %v, want %v (seen=%d)", label, got.Resumable, wantResumable, seenInput)
		}
		if got.HasContext != wantHasContext {
			t.Fatalf("%s hasContext = %v, want %v", label, got.HasContext, wantHasContext)
		}
		if needWorkdir && got.LastWorkdir != wantWorkdir {
			t.Fatalf("%s lastWorkdir = %q, want %q", label, got.LastWorkdir, wantWorkdir)
		}
		if !needWorkdir && got.LastWorkdir != "" {
			t.Fatalf("%s lastWorkdir = %q, want empty when needWorkdir=false", label, got.LastWorkdir)
		}
	}

	// Empty conversation.
	assertParity("empty", 0, true)
	assertParity("empty-nonzero", 999, false)

	// Append a CLI input with workdir, plus 200 non-CLI entries to exercise paging and early stop.
	appendEntry := func(d durable.EntryDraft) durable.EntryID {
		t.Helper()
		val, err := conv.Commit(ctx, func(tx durable.Tx) (any, error) {
			return tx.AppendEntry(conv.ID(), d)
		})
		if err != nil {
			t.Fatal(err)
		}
		return val.(durable.EntryRecord).ID
	}
	cliData, err := durable.ToJSONValue(inputMetadata{
		RequestID: "req-1",
		Content:   "first cli question",
		CLI:       &CLITarget{Cwd: "/repo/one", Model: ModelRef{Provider: "oar", ModelID: "m"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	firstCLI := appendEntry(durable.EntryDraft{
		Kind:  "dex.user",
		Data:  cliData,
		Model: []ai.Message{ai.UserMessage{Content: ai.UserText("first cli question")}},
	})
	assertParity("after-first-cli", int64(firstCLI), true)
	assertParity("after-first-cli-no-workdir", int64(firstCLI), false)

	var lastEntry durable.EntryID
	for range 200 {
		lastEntry = appendEntry(durable.EntryDraft{
			Kind:  "pi.assistant",
			Model: []ai.Message{ai.AssistantMessage{StopReason: ai.StopReasonStop, Content: []ai.AssistantContentBlock{ai.TextContent{Text: "reply"}}}},
		})
	}
	assertParity("after-200-replies", int64(lastEntry), true)
	assertParity("after-200-replies-old-seen", int64(firstCLI), true)

	// Switched cwd.
	cliData2, err := durable.ToJSONValue(inputMetadata{
		RequestID: "req-2",
		Content:   "second cli question",
		CLI:       &CLITarget{Cwd: "/repo/two", Model: ModelRef{Provider: "oar", ModelID: "m"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	secondCLI := appendEntry(durable.EntryDraft{
		Kind:  "dex.user",
		Data:  cliData2,
		Model: []ai.Message{ai.UserMessage{Content: ai.UserText("second cli question")}},
	})
	assertParity("after-cwd-switch", int64(secondCLI), true)

	// Compaction marker invalidates seenInput before head and keeps seenInput at or after head.
	keepFrom := secondCLI
	compactID := appendEntry(durable.EntryDraft{
		Kind:  durable.CompactionEntry.Kind,
		Head:  &keepFrom,
		Model: []ai.Message{ai.UserMessage{Content: ai.UserText("compaction summary")}},
	})
	assertParity("compacted-before-head", int64(firstCLI), true)
	assertParity("compacted-at-head", int64(compactID), true)
	assertParity("compacted-between-keep-and-head", int64(secondCLI), true)

	// Omit the compaction summary via edit so only omitted/empty entries exist? Still keeps secondCLI.
	omitEdit := appendEntry(durable.EntryDraft{
		Kind:  "edit",
		Edits: []durable.ContextEdit{{Target: compactID, Action: durable.ContextOmit}},
	})
	assertParity("after-omit-summary", int64(omitEdit), true)

	// Reset clears context and invalidates older seenInput.
	resetID := appendEntry(durable.EntryDraft{Kind: durable.ResetEntry.Kind, HeadSelf: true})
	assertParity("after-reset-old", int64(omitEdit), true)
	assertParity("after-reset-self", int64(resetID), true)
}
