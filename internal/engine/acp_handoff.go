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
	acpHandoffHeader = "Context from earlier in this Dex session:\n"
	acpHandoffInput  = "\nUser message:\n"
	acpHandoffSystem = "\nCurrent input:\n"
	acpHandoffBudget = (64 << 10) - len(acpHandoffHeader) - max(len(acpHandoffInput), len(acpHandoffSystem))
)

// AcpHistory is the effective context immediately before an ACP input.
type AcpHistory struct {
	view durable.ContextView
}

func (a *Bots) AcpHistory(ctx context.Context, ref Ref, before int64) (AcpHistory, error) {
	if err := a.begin(ref.BotID); err != nil {
		return AcpHistory{}, err
	}
	defer a.end(ref.BotID)
	conversation, err := a.conversation(ctx, ref)
	if err != nil {
		return AcpHistory{}, err
	}
	var options *durable.ContextOptions
	if before != 0 {
		options = &durable.ContextOptions{At: new(durable.EntryId(before))}
	}
	view, err := conversation.Context(ctx, options)
	if err != nil {
		return AcpHistory{}, err
	}
	if before != 0 {
		i := slices.IndexFunc(view.Entries, func(entry durable.EntryRecord) bool { return int64(entry.Id) == before })
		if i < 0 {
			return AcpHistory{}, fmt.Errorf("ACP input %d is not in the active context", before)
		}
		view.Entries, view.Contributions = view.Entries[:i], view.Contributions[:i]
	}
	return AcpHistory{view: view}, nil
}

// Continuous is true only when the CLI's last confirmed answer ends the effective context.
func (h AcpHistory) Continuous(seenTask int64) bool {
	if seenTask == 0 {
		return false
	}
	for i, entry := range slices.Backward(h.view.Entries) {
		if entry.Kind == durable.ResetEntry.Kind || entry.Kind == durable.CompactionEntry.Kind {
			return false
		}
		messages := h.view.Contributions[i]
		if len(messages) == 0 {
			continue
		}
		answer, ok := messages[0].(ai.AssistantMessage)
		if len(messages) == 1 && ok && answer.API == "acp" && answer.StopReason == ai.StopReasonStop && entry.ByTaskId != nil && int64(*entry.ByTaskId) == seenTask {
			// PiG places the head first in the view, even when it was appended after a kept answer.
			return h.view.Head == nil || h.view.Head.Id <= entry.Id
		}
		return false
	}
	return false
}

// LastProject returns the saved project selection, before host canonicalization.
func (h AcpHistory) LastProject() string {
	for _, entry := range slices.Backward(h.view.Entries) {
		if isDexInputEntry(entry.Kind) {
			if target := metadata(entry.Data).ACP; target != nil {
				return target.Cwd
			}
			break
		}
	}
	return ""
}

// HasContext reports whether a replacement can carry earlier messages.
func (h AcpHistory) HasContext() bool { return len(h.lines()) != 0 }

// Prompt adds the effective transcript to the first input of a new CLI session.
func (h AcpHistory) Prompt(request AcpRequest) string {
	lines := h.lines()
	if len(lines) == 0 {
		return request.Text
	}
	var size int
	for _, line := range lines {
		size += len(line.text) + len(line.output) + 1
	}
	var cut int
	if size > acpHandoffBudget {
		original := size
		for i := range lines {
			size -= len(lines[i].output)
			lines[i].output = ""
		}
		// Reserve room for the count. Drop old turns before shortening the text we keep.
		const limit = acpHandoffBudget - 80
		keepFrom := lines[len(lines)-1].turn
		for _, line := range slices.Backward(lines) {
			if line.assistant {
				keepFrom = line.turn
				break
			}
		}
		firstUser := slices.IndexFunc(lines, func(line handoffLine) bool { return line.user })
		for start := 0; start < len(lines) && size > limit && lines[start].turn < keepFrom; {
			turn := lines[start].turn
			end := start + 1
			for end < len(lines) && lines[end].turn == turn {
				end++
			}
			if turn != 0 {
				for i := start; i < end; i++ {
					if i != firstUser {
						size -= len(lines[i].text) + 1
						lines[i].text = ""
					}
				}
			}
			start = end
		}
		lines = slices.DeleteFunc(lines, func(line handoffLine) bool { return line.text == "" })
		if size > limit {
			// Preserve the start of the first user message and the last pair even if
			// one entry alone exceeds the budget. Drop excess tool lines in that case.
			lastUser := -1
			for i, line := range slices.Backward(lines) {
				if line.user {
					lastUser = i
					break
				}
			}
			firstUser = slices.IndexFunc(lines, func(line handoffLine) bool { return line.user })
			lastAnswer := -1
			for i, line := range slices.Backward(lines) {
				if line.assistant {
					lastAnswer = i
					break
				}
			}
			var keep []handoffLine
			for i, line := range lines {
				paired := lastAnswer >= 0 && line.user && line.turn == lines[lastAnswer].turn
				if i == firstUser || i == lastUser || i == lastAnswer || paired || (i == 0 && line.turn == 0) {
					keep = append(keep, line)
				}
			}
			if len(keep) == 0 {
				keep = lines[len(lines)-1:]
			}
			share := limit/len(keep) - 1
			size = 0
			for i := range keep {
				keep[i].text = compactPreview(keep[i].text, share)
				size += len(keep[i].text) + 1
			}
			lines = keep
		}
		cut = original - size
	}
	var out strings.Builder
	out.WriteString(acpHandoffHeader)
	for _, line := range lines {
		out.WriteString(line.text)
		out.WriteString(line.output)
		out.WriteByte('\n')
	}
	if cut > 0 {
		fmt.Fprintf(&out, "[%d bytes of earlier context omitted.]\n", cut)
	}
	if request.EntryKind == "dex.user" {
		out.WriteString(acpHandoffInput)
	} else {
		out.WriteString(acpHandoffSystem)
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

func (h AcpHistory) lines() []handoffLine {
	var lines []handoffLine
	turn := 0
	for i, entry := range h.view.Entries {
		for _, message := range h.view.Contributions[i] {
			switch msg := message.(type) {
			case ai.UserMessage:
				_, text := compactText(msg)
				switch entry.Kind {
				case durable.CompactionEntry.Kind, durable.ResetEntry.Kind:
					if text != "" {
						lines = append(lines, handoffLine{text: text})
					}
				default:
					if entry.Kind == "dex.user" {
						if m := metadata(entry.Data); len(m.Attachments) > 0 {
							text = m.Content // The native prompt contains attachment paths.
						}
					}
					if text != "" {
						turn++
						lines = append(lines, handoffLine{text: acpInputLabel(entry.Kind) + text, turn: turn, user: true})
					}
				}
			case ai.AssistantMessage:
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
						if call.Namespace == acpToolNamespace {
							output, _ = call.Arguments["output"].(string)
						}
						lines = append(lines, handoffLine{text: acpToolLine(call), output: handoffOutput(output), turn: turn, callID: call.ID, cliCall: call.Namespace == acpToolNamespace})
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

func acpInputLabel(kind string) string {
	switch kind {
	case "dex.task_wake":
		return "Task wake: "
	case "dex.wake":
		return "Wake: "
	case "dex.session_result", legacyResultEntry:
		return "Session result: "
	default:
		return "User: "
	}
}

func acpToolLine(call ai.ToolCall) string {
	name, _ := call.Arguments["name"].(string)
	title, _ := call.Arguments["title"].(string)
	status, _ := call.Arguments["status"].(string)
	oneLine := func(s string) string { return compactPreview(strings.Join(strings.Fields(s), " "), 160) }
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
