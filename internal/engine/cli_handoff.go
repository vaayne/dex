package engine

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

const (
	cliHandoffHeader     = "Context from earlier in this Dex session:\n"
	cliHandoffInput      = "\nUser message:\n"
	cliHandoffParent     = "\nParent message:\n"
	cliHandoffSystem     = "\nCurrent input:\n"
	cliHandoffAutomation = "\nAutomation input:\n"
	cliHandoffBudget     = (64 << 10) - len(cliHandoffHeader) - max(len(cliHandoffInput), len(cliHandoffParent), len(cliHandoffSystem), len(cliHandoffAutomation))
)

// CLIPrompt keeps both views of the same pre-claim snapshot in case OAR refuses a resume.
type CLIPrompt struct {
	Request                   CLIRequest
	ToolSuffix, OfflineSuffix string
	History, Missed           CLIHistory
	LoadHistory               func(context.Context) (CLIHistory, error)
}

// CLIHistory is the effective context immediately before a CLI input.
type CLIHistory struct {
	view    durable.ContextView
	missed  bool
	partial bool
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
		options = &durable.ContextOptions{At: new(durable.EntryID(before))}
	}
	view, err := conversation.Context(ctx, options)
	if err != nil {
		return CLIHistory{}, err
	}
	if before != 0 {
		i := slices.IndexFunc(view.Entries, func(entry durable.EntryRecord) bool { return int64(entry.ID) == before })
		if i < 0 {
			return CLIHistory{}, fmt.Errorf("CLI input %d is not in the active context", before)
		}
		view.Entries, view.Contributions = view.Entries[:i], view.Contributions[:i]
	}
	return CLIHistory{view: view}, nil
}

func buildCLIContributions(entries []durable.EntryRecord, edits map[durable.EntryID]durable.ContextEdit) [][]ai.Message {
	contributions := make([][]ai.Message, len(entries))
	for i, entry := range entries {
		contributions[i] = harness.ContextContribution(entry, edits)
	}
	return contributions
}

func cliBeforeState(ctx context.Context, conversation interface {
	Entries(context.Context, durable.EntryQuery, int, durable.Cursor) (durable.Page[durable.EntryRecord, durable.Cursor], error)
	LatestHead(context.Context, *durable.EntryID) (*durable.EntryRecord, error)
}, before int64) (head *durable.EntryRecord, beforeEntry *durable.EntryRecord, err error) {
	var beforePtr *durable.EntryID
	if before != 0 {
		beforeID := durable.EntryID(before)
		page, err := conversation.Entries(ctx, durable.EntryQuery{
			MinEntryID: &beforeID, MaxEntryID: &beforeID, OmitData: true,
		}, 1, nil)
		if err != nil {
			return nil, nil, err
		}
		if len(page.Items) != 1 {
			return nil, nil, fmt.Errorf("CLI input %d is not in the active context", before)
		}
		entry := page.Items[0]
		beforeEntry = &entry
		beforePtr = &beforeID
	}
	head, err = conversation.LatestHead(ctx, beforePtr)
	if err != nil {
		return nil, nil, err
	}
	if before != 0 && head != nil {
		beforeID := durable.EntryID(before)
		if (head.Head != nil && beforeID < *head.Head) || (beforeID != head.ID && beforeEntry.Head != nil) {
			return nil, nil, fmt.Errorf("CLI input %d is not in the active context", before)
		}
	}
	return head, beforeEntry, nil
}

// CLIResumeHistory checks whether seenInput is still active before `before` and
// loads only entries strictly in (seenInput, before).
func (a *Bots) CLIResumeHistory(ctx context.Context, ref Ref, before, seenInput int64) (missed CLIHistory, resumable bool, err error) {
	if err := a.begin(ref.BotID); err != nil {
		return CLIHistory{}, false, err
	}
	defer a.end(ref.BotID)
	conversation, err := a.conversation(ctx, ref)
	if err != nil {
		return CLIHistory{}, false, err
	}
	head, beforeEntry, err := cliBeforeState(ctx, conversation, before)
	if err != nil {
		return CLIHistory{}, false, err
	}
	if seenInput <= 0 ||
		(before != 0 && seenInput >= before) ||
		(head != nil && int64(head.ID) > seenInput) ||
		(head != nil && head.Head != nil && seenInput < int64(*head.Head)) {
		return CLIHistory{}, false, nil
	}
	if head == nil || int64(head.ID) != seenInput {
		seenID := durable.EntryID(seenInput)
		page, err := conversation.Entries(ctx, durable.EntryQuery{
			MinEntryID: &seenID, MaxEntryID: &seenID, OmitData: true,
		}, 1, nil)
		if err != nil {
			return CLIHistory{}, false, err
		}
		if len(page.Items) != 1 || page.Items[0].Head != nil {
			return CLIHistory{}, false, nil
		}
	}
	minID := durable.EntryID(seenInput + 1)
	if head != nil && int64(head.ID) == seenInput && head.Head != nil && *head.Head < head.ID {
		minID = *head.Head
	} else if before != 0 && int64(minID) >= before {
		return CLIHistory{missed: true}, true, nil
	}
	query := durable.EntryQuery{Order: new(durable.ScanAscending), MinEntryID: &minID}
	if before != 0 {
		query.MaxEntryID = new(durable.EntryID(before - 1))
	}
	edits := make(map[durable.EntryID]durable.ContextEdit)
	var active []durable.EntryRecord
	var cursor durable.Cursor
	for {
		page, err := conversation.Entries(ctx, query, 64, cursor)
		if err != nil {
			return CLIHistory{}, false, err
		}
		for _, e := range page.Items {
			for _, edit := range e.Edits {
				edits[edit.Target] = edit
			}
			if head != nil && e.Head != nil {
				continue
			}
			active = append(active, e)
		}
		if page.Next == nil {
			break
		}
		cursor = *page.Next
	}
	if beforeEntry != nil {
		for _, edit := range beforeEntry.Edits {
			edits[edit.Target] = edit
		}
	}
	contributions := buildCLIContributions(active, edits)
	return CLIHistory{
		view:   durable.ContextView{Head: head, Entries: active, Contributions: contributions},
		missed: true,
	}, true, nil
}

// CLIHandoffHistory loads the active head plus a bounded suffix of turns from
// the tail covering cliHandoffBudget without scanning an entire long history.
func (a *Bots) CLIHandoffHistory(ctx context.Context, ref Ref, before int64) (CLIHistory, error) {
	if err := a.begin(ref.BotID); err != nil {
		return CLIHistory{}, err
	}
	defer a.end(ref.BotID)
	conversation, err := a.conversation(ctx, ref)
	if err != nil {
		return CLIHistory{}, err
	}
	head, beforeEntry, err := cliBeforeState(ctx, conversation, before)
	if err != nil {
		return CLIHistory{}, err
	}
	edits := make(map[durable.EntryID]durable.ContextEdit)
	if beforeEntry != nil {
		for _, edit := range beforeEntry.Edits {
			edits[edit.Target] = edit
		}
	}
	query := durable.EntryQuery{Order: new(durable.ScanDescending)}
	if before != 0 {
		query.MaxEntryID = new(durable.EntryID(before - 1))
	}
	if head != nil && head.Head != nil {
		query.MinEntryID = head.Head
	}
	var entries []durable.EntryRecord
	var contributions [][]ai.Message
	var pending durable.ContextView
	var size int
	partial := false
	limit := 32
	var cursor durable.Cursor
scan:
	for {
		page, err := conversation.Entries(ctx, query, limit, cursor)
		if err != nil {
			return CLIHistory{}, err
		}
		for i, e := range page.Items {
			collectReverseEdits(edits, e)
			if head != nil && e.Head != nil {
				continue
			}
			messages := harness.ContextContribution(e, edits)
			entries = append(entries, e)
			contributions = append(contributions, messages)
			// Render only complete turns. A call and its final result can span pages.
			start := cliTurnStart(e, messages)
			pending.Entries = append(pending.Entries, e)
			pending.Contributions = append(pending.Contributions, messages[max(start, 0):])
			if start < 0 {
				continue
			}
			slices.Reverse(pending.Entries)
			slices.Reverse(pending.Contributions)
			size += handoffSize(CLIHistory{view: pending}.lines(false))
			if size > cliHandoffBudget && (i+1 < len(page.Items) || page.Next != nil) {
				partial = true
				contributions[len(contributions)-1] = messages[start:]
				break scan
			}
			pending.Entries = pending.Entries[:0]
			pending.Contributions = pending.Contributions[:0]
			// A replacement may also contain the end of the preceding turn.
			if start > 0 {
				pending.Entries = append(pending.Entries, e)
				pending.Contributions = append(pending.Contributions, messages[:start])
			}
		}
		if page.Next == nil {
			break
		}
		cursor = *page.Next
		limit = 64
	}
	if head != nil {
		collectReverseEdits(edits, *head)
		entries = append(entries, *head)
		contributions = append(contributions, harness.ContextContribution(*head, edits))
	}
	slices.Reverse(entries)
	slices.Reverse(contributions)
	return CLIHistory{view: durable.ContextView{Head: head, Entries: entries, Contributions: contributions}, partial: partial}, nil
}

func collectReverseEdits(edits map[durable.EntryID]durable.ContextEdit, entry durable.EntryRecord) {
	for _, edit := range slices.Backward(entry.Edits) {
		if _, exists := edits[edit.Target]; !exists {
			edits[edit.Target] = edit
		}
	}
}

func cliTurnStart(entry durable.EntryRecord, messages []ai.Message) int {
	switch entry.Kind {
	case durable.CompactionEntry.Kind, durable.ResetEntry.Kind:
		return -1
	case cliSteerKind:
		if metadata(entry.Data).Content != "" {
			return 0
		}
		return -1
	}
	for i, message := range messages {
		if user, ok := message.(ai.UserMessage); ok && cliUserText(entry, user) != "" {
			return i
		}
	}
	return -1
}

func cliUserText(entry durable.EntryRecord, msg ai.UserMessage) string {
	m := metadata(entry.Data)
	if isDexInputEntry(entry.Kind) && (len(m.Attachments) > 0 || m.HasSuffix || m.HasTask) {
		return m.Content
	}
	_, text := compactText(msg)
	return text
}

// CLIBindingStatus summarizes whether a CLI binding can resume without loading
// the full active history.
type CLIBindingStatus struct {
	Resumable   bool
	LastWorkdir string
	HasContext  bool
}

// CLIBindingStatus matches CLIHistory.Since, LastWorkdir, and HasContext while
// scanning backwards only until the needed fields are resolved.
func (a *Bots) CLIBindingStatus(ctx context.Context, ref Ref, seenInput int64, needWorkdir bool) (CLIBindingStatus, error) {
	if err := a.begin(ref.BotID); err != nil {
		return CLIBindingStatus{}, err
	}
	defer a.end(ref.BotID)
	conversation, err := a.conversation(ctx, ref)
	if err != nil {
		return CLIBindingStatus{}, err
	}
	head, err := conversation.LatestHead(ctx, nil)
	if err != nil {
		return CLIBindingStatus{}, err
	}
	var status CLIBindingStatus
	if seenInput > 0 &&
		(head == nil || int64(head.ID) <= seenInput) &&
		(head == nil || head.Head == nil || seenInput >= int64(*head.Head)) {
		if head != nil && int64(head.ID) == seenInput {
			status.Resumable = true
		} else {
			seen := durable.EntryID(seenInput)
			page, err := conversation.Entries(ctx, durable.EntryQuery{
				MinEntryID: &seen, MaxEntryID: &seen, OmitData: true,
			}, 1, nil)
			if err != nil {
				return CLIBindingStatus{}, err
			}
			status.Resumable = len(page.Items) == 1 && page.Items[0].Head == nil
		}
	}
	query := durable.EntryQuery{Order: new(durable.ScanDescending)}
	if head != nil && head.Head != nil {
		query.MinEntryID = head.Head
	}
	edits := make(map[durable.EntryID]durable.ContextEdit)
	foundWorkdir := false
	var cursor durable.Cursor
	limit := 16
	for {
		page, err := conversation.Entries(ctx, query, limit, cursor)
		if err != nil {
			return CLIBindingStatus{}, err
		}
		for _, e := range page.Items {
			collectReverseEdits(edits, e)
			if head != nil && e.Head != nil {
				continue
			}
			if needWorkdir && !foundWorkdir && isDexInputEntry(e.Kind) {
				if target := metadata(e.Data).CLI; target != nil {
					status.LastWorkdir = target.Cwd
					foundWorkdir = true
				}
			}
			if !status.HasContext && entryHasCLIContext(e, edits) {
				status.HasContext = true
			}
			if status.HasContext && (!needWorkdir || foundWorkdir) {
				return status, nil
			}
		}
		if page.Next == nil {
			break
		}
		cursor = *page.Next
		limit = 64
	}
	if head != nil {
		if needWorkdir && !foundWorkdir && isDexInputEntry(head.Kind) {
			if target := metadata(head.Data).CLI; target != nil {
				status.LastWorkdir = target.Cwd
			}
		}
		if !status.HasContext && entryHasCLIContext(*head, edits) {
			status.HasContext = true
		}
	}
	return status, nil
}

func entryHasCLIContext(entry durable.EntryRecord, edits map[durable.EntryID]durable.ContextEdit) bool {
	h := CLIHistory{view: durable.ContextView{Entries: []durable.EntryRecord{entry}, Contributions: [][]ai.Message{harness.ContextContribution(entry, edits)}}}
	return h.HasContext()
}

// Since returns the context the bound CLI has not seen. A new context head
// invalidates the anchor even if compaction kept the input.
func (h CLIHistory) Since(seenInput int64) (CLIHistory, bool) {
	if seenInput == 0 || (h.view.Head != nil && int64(h.view.Head.ID) > seenInput) {
		return CLIHistory{}, false
	}
	for i, entry := range slices.Backward(h.view.Entries) {
		if int64(entry.ID) == seenInput {
			h.view.Entries, h.view.Contributions = h.view.Entries[i+1:], h.view.Contributions[i+1:]
			h.missed = true
			return h, true
		}
	}
	return CLIHistory{}, false
}

// LastWorkdir returns the last CLI workdir selection, before host canonicalization.
func (h CLIHistory) LastWorkdir() string {
	for _, entry := range slices.Backward(h.view.Entries) {
		if isDexInputEntry(entry.Kind) {
			if target := metadata(entry.Data).CLI; target != nil {
				return target.Cwd
			}
		}
	}
	return ""
}

// LastCLIInput returns the newest CLI input entry and its submission request ID in the active context.
func (h CLIHistory) LastCLIInput() (entryID int64, requestID string, ok bool) {
	for _, entry := range slices.Backward(h.view.Entries) {
		if !isDexInputEntry(entry.Kind) {
			continue
		}
		m := metadata(entry.Data)
		if m.CLI != nil && m.RequestID != "" {
			return int64(entry.ID), m.RequestID, true
		}
	}
	return 0, "", false
}

// InputRequestID returns the submission request ID stored on entryID, or "" when absent.
func (h CLIHistory) InputRequestID(entryID int64) string {
	if entryID == 0 {
		return ""
	}
	for _, entry := range slices.Backward(h.view.Entries) {
		if int64(entry.ID) == entryID {
			if isDexInputEntry(entry.Kind) {
				return metadata(entry.Data).RequestID
			}
			return ""
		}
	}
	return ""
}

// HasContext reports whether a replacement can carry earlier messages.
func (h CLIHistory) HasContext() bool {
	return len(h.lines(true)) != 0
}

func (r CLIRequest) slashCommand() bool {
	return r.EntryKind == "dex.user" && r.Origin != "automation" && r.Origin != "parent" && strings.HasPrefix(strings.TrimSpace(r.Text), "/")
}

func (r CLIRequest) inputHeader() string {
	if r.EntryKind != "dex.user" {
		return cliHandoffSystem
	}
	if r.Origin == "parent" {
		return cliHandoffParent
	}
	if r.Origin == "dream" {
		return "\nDream records:\n"
	}
	if r.Origin == "automation" {
		return cliHandoffAutomation
	}
	return cliHandoffInput
}

// Prompt adds earlier context to a new input.
func (h CLIHistory) Prompt(request CLIRequest) string {
	lines := h.lines(false)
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
	if h.partial {
		out.WriteString("[Earlier context omitted.]\n")
	} else if cut > 0 {
		fmt.Fprintf(&out, "[%d bytes of earlier context omitted.]\n", cut)
	}
	out.WriteString(request.inputHeader())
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

func (h CLIHistory) lines(firstOnly bool) []handoffLine {
	var lines []handoffLine
	turn := 0
	for i, entry := range h.view.Entries {
		if entry.Kind == cliSteerKind {
			if h.missed {
				continue
			}
			m := metadata(entry.Data)
			if m.Content != "" {
				turn++
				lines = append(lines, handoffLine{text: cliInputLabel(entry.Kind, m.Origin) + m.Content, turn: turn, user: true})
			}
			continue
		}
		for _, message := range h.view.Contributions[i] {
			switch msg := message.(type) {
			case ai.UserMessage:
				text := cliUserText(entry, msg)
				if text == "" {
					continue
				}
				switch entry.Kind {
				case durable.CompactionEntry.Kind, durable.ResetEntry.Kind:
					lines = append(lines, handoffLine{text: text})
				default:
					turn++
					lines = append(lines, handoffLine{text: cliInputLabel(entry.Kind, metadata(entry.Data).Origin) + text, turn: turn, user: true})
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
						cliCall := cliToolNamespaceMatches(call.Namespace)
						if cliCall {
							output, _ = call.Arguments["output"].(string)
						}
						lines = append(lines, handoffLine{text: cliToolLine(call), output: handoffOutput(output), turn: turn, callID: call.ID, cliCall: cliCall})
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
			if firstOnly && len(lines) > 0 {
				return lines
			}
		}
	}
	return lines
}

func cliInputLabel(kind, origin string) string {
	if kind == "dex.user" && origin == "parent" {
		return "Parent: "
	}
	if kind == "dex.user" && origin == "automation" {
		return "Automation: "
	}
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
