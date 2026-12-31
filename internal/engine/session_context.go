package engine

import (
	"context"
	"slices"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/internal/dexoar"
)

type ContextReport struct {
	dexoar.ContextBreakdown
	Estimated     bool
	Resources     *dexoar.SessionResources
	LatestTurn    *TurnUsage
	SessionTotals SessionTotals
}

type TurnUsage struct {
	Input, Output, CacheRead, CacheWrite int
	CacheHitRate                         *float64
}

type SessionTotals struct {
	TurnUsage
	Turns, Compactions int
}

// SessionContext reports the active transcript and the usage retained in session history.
func (a *Bots) SessionContext(ctx context.Context, ref Ref, opts Options, report *CLIUsage) (ContextReport, error) {
	out := ContextReport{Estimated: true}
	var active durable.ContextView
	physical := ref.BotID
	if ref.ID != 0 {
		key, err := a.executionKey(ctx, ref)
		if err != nil {
			return out, err
		}
		ref.BotID = key
		if a.config.RuntimeStorage != nil {
			physical, err = a.config.RuntimeStorage(ctx, key)
			if err != nil {
				return out, err
			}
		}
		if err := a.begin(ref.BotID); err != nil {
			return out, err
		}
		defer a.end(ref.BotID)
		conversation, err := a.conversation(ctx, ref)
		if err != nil {
			return out, err
		}
		active, err = conversation.Context(ctx, nil)
		if err != nil {
			return out, err
		}
		if err := a.readSessionUsage(ctx, ref, conversation, active, &out); err != nil {
			return out, err
		}
	}

	if opts.CLI {
		// Reports and warm handles can still belong to the context before Reset.
		if active.Head != nil && active.Head.Kind == durable.ResetEntry.Kind &&
			!slices.ContainsFunc(active.Messages, func(message ai.Message) bool {
				m, ok := message.(ai.AssistantMessage)
				return ok && cliMessage(m.API)
			}) {
			out.ContextBreakdown, out.Estimated = cliContext(active, nil, nil)
			// A reset clears occupancy, but the model still has the same capacity.
			out.ContextWindow = a.modelContextWindow(ctx, physical, opts.Model)
			if report != nil && report.Size > 0 {
				out.ContextWindow = report.Size
			}
			return out, nil
		}
		info, err := a.InspectDexOAR(ctx, ref)
		if err != nil {
			return out, err
		}
		out.Resources = info.Resources
		out.ContextBreakdown, out.Estimated = cliContext(active, report, info.ContextBreakdown)
		return out, nil
	}

	out.ContextWindow = a.modelContextWindow(ctx, physical, opts.Model)
	system := ai.GetCurrentSystemMessage(active.Messages)
	systemTokens := ai.EstimateTextTokens(opts.Instructions)
	var toolTokens int
	if system != nil {
		systemTokens = ai.EstimateTextTokens(ai.GetSystemMessageText(*system))
		toolTokens = ai.EstimateMessageTokens(ai.SystemMessage{ToolsAdded: system.ToolsAdded})
	}
	out.Categories = append([]dexoar.ContextCategory{
		{Name: "System prompt", Kind: "used", Tokens: int64(systemTokens)},
		{Name: "Tools", Kind: "used", Tokens: int64(toolTokens)},
	}, messageCategories(active.Messages)...)
	out.Tokens = categoryTokens(out.Categories)
	if usage := ai.EstimateContextTokens(active.Messages); usage.LastUsageIndex >= 0 {
		m, ok := active.Messages[usage.LastUsageIndex].(ai.AssistantMessage)
		if ok && !cliMessage(m.API) {
			out.Tokens = int64(usage.UsageTokens)
			scaleCategories(out.Categories, out.Tokens)
		}
	}
	return out, nil
}

func (a *Bots) modelContextWindow(ctx context.Context, botID string, ref ModelRef) int64 {
	model := a.Catalog.Models.GetModel(ref.Provider, ref.ModelID)
	if model == nil && !a.Catalog.needsModelIDs(ref.Provider) && a.config.FallbackModel != nil {
		fallback := a.config.FallbackModel(ctx, botID)
		model = a.Catalog.Models.GetModel(fallback.Provider, fallback.ModelID)
	}
	if model == nil {
		return 0
	}
	window := model.Capabilities.ContextWindow
	if a.config.ContextWindow != nil {
		if limit := a.config.ContextWindow(ctx, botID); limit > 0 {
			window = min(window, limit)
		}
	}
	return int64(window)
}

type sessionUsageState struct {
	lastEntryID durable.EntryID
	totals      SessionTotals
	latestTurn  *TurnUsage
	turn        TurnUsage
	open        bool
	measured    bool
	failed      bool
}

func (s sessionUsageState) clone() sessionUsageState {
	if s.latestTurn != nil {
		s.latestTurn = new(*s.latestTurn)
	}
	return s
}

func (s *sessionUsageState) finish() {
	if !s.open {
		return
	}
	s.totals.Turns++
	s.latestTurn = nil
	if s.measured {
		s.turn.setCacheHitRate()
		s.latestTurn = new(s.turn)
	}
	s.turn = TurnUsage{}
	s.open, s.measured, s.failed = false, false, false
}

func (s *sessionUsageState) consume(entry durable.EntryRecord) {
	switch {
	case entry.Kind == durable.ResetEntry.Kind:
		s.finish()
	case entry.Kind == durable.CompactionEntry.Kind || cliCompacted(entry):
		s.totals.Compactions++
	case s.failed && (entry.Kind == durable.UserEntry.Kind || isDexInputEntry(entry.Kind)):
		s.finish()
	}
	for _, message := range entry.Model {
		m, ok := message.(ai.AssistantMessage)
		if !ok {
			continue
		}
		s.open = true
		u := m.Usage
		if u.Input > 0 || u.Output > 0 || u.CacheRead > 0 || u.CacheWrite > 0 {
			s.measured = true
			s.turn.add(u)
			s.totals.add(u)
		}
		s.failed = m.StopReason == ai.StopReasonError
		if m.StopReason == ai.StopReasonStop || m.StopReason == ai.StopReasonLength || m.StopReason == ai.StopReasonAborted {
			s.finish()
		}
	}
}

func (s sessionUsageState) apply(out *ContextReport) {
	cp := s.clone()
	cp.finish()
	cp.totals.setCacheHitRate()
	out.SessionTotals = cp.totals
	out.LatestTurn = cp.latestTurn
}

func (a *Bots) clearBotUsageCacheLocked(botID string) {
	for ref := range a.usageCache {
		if ref.BotID == botID {
			delete(a.usageCache, ref)
		}
	}
}

// Read the original messages, including those before the active head and those
// with no display item. A tool round contributes usage to the same user turn.
// Cache the pre-final-finish state so repeat opens only scan new entries while
// keeping in-progress multi-tool turns open.
func (a *Bots) readSessionUsage(ctx context.Context, ref Ref, c harness.Conversation, active durable.ContextView, out *ContextReport) error {
	var tail durable.EntryID
	for _, entry := range active.Entries {
		tail = max(tail, entry.ID)
	}
	if tail == 0 {
		return nil
	}
	a.mu.Lock()
	cached, ok := a.usageCache[ref]
	a.mu.Unlock()
	var state sessionUsageState
	if ok && cached.lastEntryID <= tail {
		state = cached.clone()
	}
	if state.lastEntryID < tail {
		query := durable.EntryQuery{Order: new(durable.ScanAscending), MaxEntryID: &tail}
		if state.lastEntryID > 0 {
			query.MinEntryID = new(state.lastEntryID + 1)
		}
		var cursor durable.Cursor
		for {
			page, err := c.Entries(ctx, query, 256, cursor)
			if err != nil {
				return err
			}
			for _, entry := range page.Items {
				state.consume(entry)
			}
			if page.Next == nil {
				break
			}
			cursor = *page.Next
		}
		state.lastEntryID = tail
		a.mu.Lock()
		if a.resources[ref.BotID] != nil {
			a.usageCache[ref] = state.clone()
		}
		a.mu.Unlock()
	}
	state.apply(out)
	return nil
}

func cliCompacted(entry durable.EntryRecord) bool {
	if entry.Kind != compactionNoteKind {
		return false
	}
	note, err := durable.FromJSONValue[compactionNote](entry.Data)
	return err == nil && note.Outcome == ""
}

func (u *TurnUsage) add(usage ai.Usage) {
	u.Input += usage.Input
	u.Output += usage.Output
	u.CacheRead += usage.CacheRead
	u.CacheWrite += usage.CacheWrite
}

func (u *TurnUsage) setCacheHitRate() {
	if prompt := u.Input + u.CacheRead + u.CacheWrite; prompt > 0 {
		u.CacheHitRate = new(float64(u.CacheRead) / float64(prompt))
	}
}

func cliContext(active durable.ContextView, report *CLIUsage, live *dexoar.ContextBreakdown) (dexoar.ContextBreakdown, bool) {
	var out dexoar.ContextBreakdown
	measured := report != nil
	if measured {
		out.Tokens, out.ContextWindow = report.Used, report.Size
	}
	if live != nil {
		if slices.ContainsFunc(live.Categories, func(c dexoar.ContextCategory) bool { return c.Kind == "used" && c.Tokens > 0 }) {
			return *live, false
		}
		if live.ContextWindow > 0 || live.Tokens > 0 {
			measured = true
			out.Tokens = live.Tokens
			if live.ContextWindow > 0 {
				out.ContextWindow = live.ContextWindow
			}
		}
	}

	// CLI compaction leaves a passive marker. The runtime keeps an unknown
	// portion of the prefix, so estimate only messages after that marker.
	entries := active.Entries
	for i, entry := range slices.Backward(entries) {
		if cliCompacted(entry) {
			entries = entries[i+1:]
			break
		}
	}
	var messages []ai.Message
	for _, entry := range entries {
		messages = append(messages, entry.Model...)
		if entry.Kind == cliSteerKind {
			messages = append(messages, ai.UserMessage{Content: ai.UserText(metadata(entry.Data).Content)})
		}
	}
	categories := messageCategories(messages)
	known := categoryTokens(categories)
	switch {
	case !measured:
		out.Tokens = known
	case known > out.Tokens:
		scaleCategories(categories, out.Tokens)
		known = out.Tokens
	}
	out.Categories = append([]dexoar.ContextCategory{
		{Name: "System & runtime", Kind: "used", Tokens: out.Tokens - known},
	}, categories...)
	return out, true
}

func messageCategories(messages []ai.Message) []dexoar.ContextCategory {
	var user, assistant, tools int
	for _, message := range messages {
		switch m := message.(type) {
		case ai.UserMessage:
			user += ai.EstimateMessageTokens(m)
		case ai.AssistantMessage:
			text := m
			text.Content = nil
			for _, b := range m.Content {
				if call, ok := b.(ai.ToolCall); ok {
					tools += ai.EstimateMessageTokens(ai.AssistantMessage{Content: []ai.AssistantContentBlock{call}})
				} else {
					text.Content = append(text.Content, b)
				}
			}
			assistant += ai.EstimateMessageTokens(text)
		case ai.ToolResultMessage:
			tools += ai.EstimateMessageTokens(m)
		}
	}
	return []dexoar.ContextCategory{
		{Name: "User messages", Kind: "used", Tokens: int64(user)},
		{Name: "Assistant & reasoning", Kind: "used", Tokens: int64(assistant)},
		{Name: "Tool calls & results", Kind: "used", Tokens: int64(tools)},
	}
}

func categoryTokens(categories []dexoar.ContextCategory) int64 {
	var tokens int64
	for _, category := range categories {
		tokens += category.Tokens
	}
	return tokens
}

func scaleCategories(categories []dexoar.ContextCategory, used int64) {
	total := categoryTokens(categories)
	if total == 0 {
		categories[0].Tokens = used
		return
	}
	// Round cumulative boundaries so all categories add up to the total.
	var prefix, assigned int64
	for i := range categories {
		prefix += categories[i].Tokens
		next := prefix * used / total
		categories[i].Tokens = next - assigned
		assigned = next
	}
}
