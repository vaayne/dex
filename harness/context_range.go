package harness

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

// Keep raw entries, including edits carried by older markers. deriveContext
// removes superseded markers only after resolving their contributions.
type contextRange struct {
	head    *durable.EntryRecord
	tail    durable.EntryID
	entries []durable.EntryRecord
	current bool
}

type keptContext struct {
	contextRange
	expires float64
	stop    func()
}

func sameHead(a, b *durable.EntryRecord) bool { return a == b || a != nil && b != nil && a.ID == b.ID }

func (c *conversation) contextEntries(ctx context.Context, query durable.EntryQuery) ([]durable.EntryRecord, error) {
	query.Order = new(durable.ScanAscending)
	return scanAll(func(cursor durable.Cursor) (durable.Page[durable.EntryRecord, durable.Cursor], error) {
		return c.Entries(ctx, query, 256, cursor)
	})
}

// Committed entries can still be referenced by the writer. Hooks can also
// mutate a returned view. Copy at both boundaries, without retaining Data.
func contextEntry(e durable.EntryRecord) (durable.EntryRecord, error) {
	e.Data = nil
	if len(e.Edits) > 0 {
		return durable.FromJSONValue[durable.EntryRecord](e)
	}
	e.Model = slices.Clone(e.Model)
	for i, message := range e.Model {
		switch m := message.(type) {
		case ai.UserMessage:
			if blocks, ok := m.Content.(ai.UserContentBlocks); ok {
				m.Content = slices.Clone(blocks)
				e.Model[i] = m
			}
		case ai.AssistantMessage:
			if m.Diagnostics != nil || m.DurationMs != nil || slices.ContainsFunc(m.Content, func(b ai.AssistantContentBlock) bool {
				_, ok := b.(ai.ToolCall)
				return ok
			}) {
				return durable.FromJSONValue[durable.EntryRecord](e)
			}
			if m.Usage.Reasoning != nil {
				m.Usage.Reasoning = new(*m.Usage.Reasoning)
			}
			m.Content = slices.Clone(m.Content)
			e.Model[i] = m
		default:
			return durable.FromJSONValue[durable.EntryRecord](e)
		}
	}
	if e.Head != nil {
		e.Head = new(*e.Head)
	}
	if e.ByTaskID != nil {
		e.ByTaskID = new(*e.ByTaskID)
	}
	return e, nil
}

func (r contextRange) view() (durable.ContextView, error) {
	entries := make([]durable.EntryRecord, len(r.entries))
	for i, e := range r.entries {
		v, err := contextEntry(e)
		if err != nil {
			return durable.ContextView{}, err
		}
		entries[i] = v
	}
	var head *durable.EntryRecord
	if r.head != nil {
		v, err := contextEntry(*r.head)
		if err != nil {
			return durable.ContextView{}, err
		}
		head = &v
	}
	return deriveContext(head, entries), nil
}

// Called on the publication line under signals. Readers own a fixed slice
// length, so appending never changes a range already being derived.
func (h *harness) advanceContext(entry durable.EntryRecord) {
	id := entry.ConversationID
	k := h.contexts[id]
	if k == nil || !k.current {
		return
	}
	e, err := contextEntry(entry)
	if err != nil {
		h.dropContext(id)
		return
	}
	if e.Head != nil {
		if k.head != nil && *e.Head < *k.head.Head {
			h.dropContext(id)
			return
		}
		k.head = &e
		i, _ := slices.BinarySearchFunc(k.entries, *e.Head, compareEntry)
		k.entries = slices.Clone(k.entries[i:])
	}
	k.entries = append(k.entries, e)
	k.tail = e.ID
}

func compareEntry(e durable.EntryRecord, id durable.EntryID) int {
	return cmp.Compare(e.ID, id)
}

func (h *harness) contextAt(id durable.ConversationID) (contextRange, uint64) {
	h.signals.Lock()
	defer h.signals.Unlock()
	if k := h.contexts[id]; k != nil {
		if k.stop == nil || h.now() < k.expires {
			return k.contextRange, h.convEntryRev[id]
		}
		h.dropContext(id)
	}
	return contextRange{}, h.convEntryRev[id]
}

func (h *harness) keepContext(id durable.ConversationID, r contextRange, rev uint64) {
	retention := h.contextRetention()
	h.signals.Lock()
	defer h.signals.Unlock()
	if h.ctx.Err() != nil {
		return
	}
	k := h.contexts[id]
	if k != nil && k.tail >= r.tail {
		return
	}
	// An entry published during pagination is not part of this pinned read.
	// Leave the range extendible from storage, but never skip the missing suffix.
	r.current = h.convEntryRev[id] == rev
	if k == nil {
		k = &keptContext{}
		h.contexts[id] = k
	}
	k.contextRange = r
	if !h.activeContexts[id] {
		h.idleContext(id, k, retention)
	}
}

func (h *harness) contextRetention() float64 {
	s := h.settings()
	if !s.ContextRetentionSet && s.ContextRetentionMs == 0 {
		return 600000
	}
	return s.ContextRetentionMs
}

func (h *harness) dropContext(id durable.ConversationID) {
	if k := h.contexts[id]; k != nil && k.stop != nil {
		k.stop()
	}
	delete(h.contexts, id)
}

func (h *harness) idleContext(id durable.ConversationID, k *keptContext, ms float64) {
	if k.stop != nil {
		return
	}
	if ms <= 0 {
		h.dropContext(id)
		return
	}
	deadline := h.now() + ms
	k.expires = deadline
	k.stop = h.options.SetTimer(time.Duration(ms*float64(time.Millisecond)), func() {
		h.signals.Lock()
		defer h.signals.Unlock()
		if h.contexts[id] == k && k.stop != nil && k.expires == deadline {
			delete(h.contexts, id)
		}
	})
}

// Sleeping, waiting and completing tasks hold no invocation. Reuse the
// scheduler's live snapshot instead of querying storage on every generation.
func (h *harness) settleContexts(tasks []InspectionTask, changed <-chan struct{}) {
	active := make(map[durable.ConversationID]bool)
	// Go keeps a generation running inside WaitForTask while its model tools
	// are parked. Count the live tools in its place until the round ends.
	waiting := make(map[durable.TaskID]bool)
	byID := make(map[durable.TaskID]*durable.RawTask, len(tasks))
	for i := range tasks {
		t := &tasks[i].Record
		byID[t.ID] = t
		if t.Kind == ToolTask.Kind() && t.Owner != nil {
			waiting[*t.Owner] = true
		}
	}
	for _, item := range tasks {
		t := item.Record
		if t.Background || (t.State.Status != durable.TaskPending && t.State.Status != durable.TaskRunning) {
			continue
		}
		if t.Kind == GenerationTask.Kind() && waiting[t.ID] {
			continue
		}
		active[t.ConversationID] = true
		for owner := t.Owner; owner != nil; {
			parent := byID[*owner]
			if parent == nil || parent.Background {
				break
			}
			active[parent.ConversationID] = true
			delete(byID, parent.ID) // This ancestor chain has already been counted.
			owner = parent.Owner
		}
	}
	retention := h.contextRetention()
	h.signals.Lock()
	defer h.signals.Unlock()
	if changed != h.changed {
		return
	}
	h.activeContexts = active
	for id, k := range h.contexts {
		if !active[id] {
			h.idleContext(id, k, retention)
		} else if k.stop != nil {
			if h.now() >= k.expires {
				h.dropContext(id)
				continue
			}
			k.stop()
			k.stop = nil
		}
	}
}
