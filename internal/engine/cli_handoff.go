package engine

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
)

const (
	cliHandoffHeader = "Context from earlier in this Dex session:\n"
	cliHandoffInput  = "\nUser message:\n"
	cliHandoffSystem = "\nCurrent input:\n"
	cliHandoffBudget = (64 << 10) - len(cliHandoffHeader) - max(len(cliHandoffInput), len(cliHandoffSystem))
)

// CLIPrompt keeps both views of the same pre-claim snapshot in case OAR refuses a resume.
type CLIPrompt struct {
	Request         CLIRequest
	History, Missed CLIHistory
}

// CLIHistory is the effective context immediately before a CLI input.
type CLIHistory struct {
	view   durable.ContextView
	missed bool
}

func (a *Bots) CLIHistory(ctx context.Context, ref Ref, before int64) (CLIHistory, error) {
	if err := a.begin(ref.BotID); err != nil {
		return CLIHistory{}, err
	}
	defer a.end(ref.BotID)
	conversation, err := a.conversation(ctx, ref)
	if err != nil {
		return CLIHistory{}, err
	}
	var options *durable.ContextOptions
	if before != 0 {
		options = &durable.ContextOptions{At: new(durable.EntryId(before))}
	}
	view, err := conversation.Context(ctx, options)
	if err != nil {
		return CLIHistory{}, err
	}
	if before != 0 {
		i := slices.IndexFunc(view.Entries, func(entry durable.EntryRecord) bool { return int64(entry.Id) == before })
		if i < 0 {
			return CLIHistory{}, fmt.Errorf("CLI input %d is not in the active context", before)
		}
		view.Entries, view.Contributions = view.Entries[:i], view.Contributions[:i]
	}
	return CLIHistory{view: view}, nil
}

// Since returns the context the bound CLI has not seen. A new context head
// invalidates the anchor even if compaction kept the input.
func (h CLIHistory) Since(seenInput int64) (CLIHistory, bool) {
	if seenInput == 0 || (h.view.Head != nil && int64(h.view.Head.Id) > seenInput) {
		return CLIHistory{}, false
	}
	for i, entry := range slices.Backward(h.view.Entries) {
		if int64(entry.Id) == seenInput {
			h.view.Entries, h.view.Contributions = h.view.Entries[i+1:], h.view.Contributions[i+1:]
			h.missed = true
			return h, true
		}
	}
	return CLIHistory{}, false
}

// LastProject returns the last CLI project selection, before host canonicalization.
func (h CLIHistory) LastProject() string {
	for _, entry := range slices.Backward(h.view.Entries) {
		if isDexInputEntry(entry.Kind) {
			if target := metadata(entry.Data).CLI; target != nil {
				return target.Cwd
			}
		}
	}
	return ""
}

// HasContext reports whether a replacement can carry earlier messages.
func (h CLIHistory) HasContext() bool {
	for i, entry := range h.view.Entries {
		for _, message := range h.view.Contributions[i] {
			switch msg := message.(type) {
			case ai.UserMessage:
				if handoffUserText(entry, msg) != "" {
					return true
				}
			case ai.AssistantMessage:
				if h.missed && cliMessage(msg.API) {
					continue
				}
				for _, block := range msg.Content {
					switch content := block.(type) {
					case ai.TextContent:
						if content.Text != "" {
							return true
						}
					case ai.ToolCall:
						return true
					}
				}
			}
		}
	}
	return false
}

// Prompt adds earlier context to a new input.
func (h CLIHistory) Prompt(request CLIRequest) string {
	lines := h.lines()
	if len(lines) == 0 {
		return request.Text
	}
	var cut int
	if size := handoffSize(lines); size > cliHandoffBudget {
		// Reserve space for the omission notice. Keep the context head and a suffix of whole turns.
		const limit = cliHandoffBudget - 80
		headEnd := slices.IndexFunc(lines, func(line handoffLine) bool { return line.turn != 0 })
		if headEnd < 0 {
			headEnd = len(lines)
		}
		head, turns := lines[:headEnd:headEnd], lines[headEnd:]
		headLimit := limit
		if len(turns) > 0 {
			headLimit /= 2
		}
		if handoffSize(head) > headLimit {
			head = []handoffLine{{text: compactPreview(head[0].text, headLimit-1)}}
		}
		left, start := limit-handoffSize(head), len(turns)
		for start > 0 {
			first := start - 1
			for first > 0 && turns[first-1].turn == turns[start-1].turn {
				first--
			}
			cost := handoffSize(turns[first:start])
			if cost > left {
				if left > 0 && !slices.ContainsFunc(turns[start:], func(line handoffLine) bool { return line.assistant }) {
					excerpt := handoffExcerpt(turns[first:start], left)
					excerpt = append(excerpt, turns[start:]...)
					turns, start = excerpt, 0
				}
				break
			}
			left, start = left-cost, first
		}
		head = append(head, turns[start:]...)
		lines = head
		cut = size - handoffSize(lines)
	}
	var out strings.Builder
	out.WriteString(cliHandoffHeader)
	for _, line := range lines {
		out.WriteString(line.text)
		out.WriteString(line.output)
		out.WriteByte('\n')
	}
	if cut > 0 {
		fmt.Fprintf(&out, "[%d bytes of earlier context omitted.]\n", cut)
	}
	if request.EntryKind == "dex.user" {
		out.WriteString(cliHandoffInput)
	} else {
		out.WriteString(cliHandoffSystem)
	}
	out.WriteString(request.Text)
	return out.String()
}

type handoffLine struct {
	text, output, callID string
	turn                 int
	user, assistant      bool
	cliCall              bool
}

func handoffSize(lines []handoffLine) (size int) {
	for _, line := range lines {
		size += len(line.text) + len(line.output) + 1
	}
	return size
}

// handoffExcerpt keeps the question and answer when the latest turn is too large.
// With no question or answer, keep the first tool line.
func handoffExcerpt(lines []handoffLine, budget int) []handoffLine {
	var kept []handoffLine
	if i := slices.IndexFunc(lines, func(line handoffLine) bool { return line.user }); i >= 0 {
		kept = append(kept, lines[i])
	}
	for _, line := range slices.Backward(lines) {
		if line.assistant {
			kept = append(kept, line)
			break
		}
	}
	if len(kept) == 0 {
		kept = append(kept, lines[0])
	}
	share := budget/len(kept) - 1
	if share < len("…") {
		return nil // compactPreview needs room for the ellipsis.
	}
	for i := range kept {
		kept[i].text = compactPreview(kept[i].text, share)
		kept[i].output = ""
	}
	return kept
}

func handoffUserText(entry durable.EntryRecord, msg ai.UserMessage) string {
	switch entry.Kind {
	case "dex.user", "dex.session_result", "dex.wake", "dex.task_wake":
		if m := metadata(entry.Data); len(m.Attachments) > 0 || m.HasSuffix {
			return m.Content // The native prompt contains attachment paths or model-only suffix.
		}
	}
	_, text := compactText(msg)
	return text
}

func (h CLIHistory) lines() []handoffLine {
	var lines []handoffLine
	turn := 0
	for i, entry := range h.view.Entries {
		for _, message := range h.view.Contributions[i] {
			switch msg := message.(type) {
			case ai.UserMessage:
				text := handoffUserText(entry, msg)
				switch entry.Kind {
				case durable.CompactionEntry.Kind, durable.ResetEntry.Kind:
					if text != "" {
						lines = append(lines, handoffLine{text: text})
					}
				default:
					if text != "" {
						turn++
						lines = append(lines, handoffLine{text: cliInputLabel(entry.Kind) + text, turn: turn, user: true})
					}
				}
			case ai.AssistantMessage:
				// Only the anchored turn can add an effective CLI answer to this binding.
				if h.missed && cliMessage(msg.API) {
					continue
				}
				var text strings.Builder
				for _, block := range msg.Content {
					if block, ok := block.(ai.TextContent); ok {
						text.WriteString(block.Text)
					}
				}
				if text.Len() != 0 {
					lines = append(lines, handoffLine{text: "Assistant: " + text.String(), turn: turn, assistant: true})
				}
				for _, block := range msg.Content {
					if call, ok := block.(ai.ToolCall); ok {
						var output string
						if cliToolNamespaceMatches(call.Namespace) {
							output, _ = call.Arguments["output"].(string)
						}
						lines = append(lines, handoffLine{text: cliToolLine(call), output: handoffOutput(output), turn: turn, callID: call.ID, cliCall: cliToolNamespaceMatches(call.Namespace)})
					}
				}
			case ai.ToolResultMessage:
				for j := len(lines) - 1; j >= 0 && lines[j].turn == turn; j-- {
					if lines[j].callID != msg.ToolCallID || lines[j].cliCall {
						continue
					}
					var output strings.Builder
					for _, block := range msg.Content {
						if text, ok := block.(ai.TextContent); ok {
							output.WriteString(text.Text)
						}
					}
					status := "completed"
					if msg.IsError {
						status = "failed"
					}
					lines[j].text += " (" + status + ")"
					lines[j].output = handoffOutput(output.String())
					break
				}
			}
		}
	}
	return lines
}

func cliInputLabel(kind string) string {
	switch kind {
	case "dex.task_wake":
		return "Task wake: "
	case "dex.wake":
		return "Wake: "
	case "dex.session_result":
		return "Session result: "
	default:
		return "User: "
	}
}

func cliToolLine(call ai.ToolCall) string {
	name, _ := call.Arguments["name"].(string)
	title, _ := call.Arguments["title"].(string)
	status, _ := call.Arguments["status"].(string)
	oneLine := func(s string) string { return compactPreview(strings.Join(strings.Fields(s), " "), 160) }
	if tool, _, ok := cliDexTool(name, call.Arguments["input"]); ok {
		name, title = tool, ""
	}
	name = cmp.Or(name, call.Name)
	line := "Tool: " + oneLine(name)
	if title != "" && title != name {
		line += " - " + oneLine(title)
	}
	if status != "" {
		line += " (" + oneLine(status) + ")"
	}
	return line
}

func handoffOutput(text string) string {
	if text == "" {
		return ""
	}
	for end, n := len(text), 0; end > 0; n++ {
		if n == 2000 {
			text = text[end:]
			break
		}
		_, size := utf8.DecodeLastRuneInString(text[:end])
		end -= size
	}
	return "\nOutput: " + text
}
