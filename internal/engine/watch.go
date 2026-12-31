package engine

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/durable"
)

// Watch owns one native subscription. A slow reader reconnects for a fresh snapshot.
type Watch struct {
	Snapshot Event
	Events   <-chan Event
	cancel   context.CancelFunc
	done     <-chan struct{}
}

// Close cancels this subscription and waits for cleanup. Other subscriptions remain active.
func (w *Watch) Close() { w.cancel(); <-w.done }

// Watch captures the snapshot and subscription at the same native revision.
func (a *Bots) Watch(ctx context.Context, ref Ref) (*Watch, error) {
	if err := a.begin(ref.BotID); err != nil {
		return nil, err
	}
	defer a.end(ref.BotID)
	conversation, resource, err := a.conversationResource(ctx, ref)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := resource.onClose(cancel)
	cleanup := func() {
		stop()
		cancel()
	}
	if err := ctx.Err(); err != nil {
		cleanup()
		return nil, err
	}
	native, err := conversation.Watch(ctx, nil)
	if err != nil {
		cleanup()
		return nil, err
	}
	active := activeContext{ref: ref, hideToolArguments: a.config.HideToolArguments}
	current, err := active.project(ctx, conversation, native.Snapshot)
	if err != nil {
		cleanup()
		native.Close()
		return nil, err
	}
	events := make(chan Event, 256)
	done := make(chan struct{})
	w := &Watch{Snapshot: current, Events: events, cancel: cancel, done: done}
	go func() {
		defer close(done)
		defer close(events)
		defer native.Close()
		defer cleanup()
		for value := range native.Changes {
			next, err := active.project(ctx, conversation, value)
			if err != nil {
				return
			}
			changes, ok := diff(current.Items, next.Items)
			if !ok || current.HistoryBefore != next.HistoryBefore {
				changes = []Event{next}
			} else if current.Running != next.Running || current.RunTarget != next.RunTarget || !reflect.DeepEqual(current.Retry, next.Retry) {
				changes = append(changes, Event{Type: "run", Running: next.Running, RunTarget: next.RunTarget, Retry: next.Retry})
			}
			current = next
			for _, event := range changes {
				select {
				case <-ctx.Done():
					return
				case events <- event:
				default:
					return
				}
			}
		}
	}()
	return w, nil
}

// snapshotTurns is the number of recent turns in a first snapshot. Older turns load as history.
// A turn counts once however many tool calls it has, because its steps fold into one row.
const snapshotTurns = 20

// snapshotEntries caps the window for a long turn, such as a child session that runs hundreds of
// tool calls for one input. Each committed step of a run sends the window again.
const snapshotEntries = 300

// activeContext keeps the recent window of the active context without retaining archived history.
// Entries are immutable, so a read pinned to the view's tail matches that revision's docs.
// Refresh on entry changes only; streamed tokens reuse the same entries.
type activeContext struct {
	hideToolArguments func(string) bool
	ref               Ref
	tail              durable.EntryID
	entries           []durable.EntryRecord
	// from is the first entry of the window, or 0 for the full context. It is fixed for the
	// subscription, so a later snapshot keeps the history cursor of the client.
	from durable.EntryID
}

func (active *activeContext) project(ctx context.Context, conversation harness.Conversation, view harness.ConversationView) (Event, error) {
	if len(view.Entries) > 0 {
		tail := view.Entries[len(view.Entries)-1].ID
		if tail != active.tail {
			if err := active.refresh(ctx, conversation, tail); err != nil {
				return Event{}, err
			}
		}
	}
	view.Entries = active.entries
	event, err := projectView(view, active.ref, active.hideToolArguments)
	event.HistoryBefore = max(event.HistoryBefore, int64(active.from))
	return event, err
}

// Read backwards from the native revision. For subsequent revisions only
// new entries are needed unless a head changes the retained range.
func (active *activeContext) refresh(ctx context.Context, c harness.Conversation, tail durable.EntryID) error {
	query := durable.EntryQuery{MaxEntryID: &tail, Order: new(durable.ScanDescending)}
	if active.tail != 0 {
		query.MinEntryID = new(active.tail + 1)
	}
	var entries []durable.EntryRecord
	var cursor durable.Cursor
	var head durable.EntryID
	turns := 0
	boundary := false
pages:
	for {
		page, err := c.Entries(ctx, query, 256, cursor)
		if err != nil {
			return err
		}
		for _, entry := range page.Items {
			if entry.ID < head {
				break pages
			}
			if entry.Head != nil {
				if head != 0 {
					continue
				}
				head = *entry.Head
			}
			// The boundary itself only needs a history cursor if an older active entry exists.
			if boundary {
				active.from = entries[len(entries)-1].ID
				break pages
			}
			entry.Edits = nil
			if !turnStart(entry) && entry.Kind != "dex.withdrawn" {
				entry.Data = nil
			}
			entries = append(entries, entry)
			if active.tail == 0 {
				if turnStart(entry) {
					turns++
				}
				boundary = turns == snapshotTurns || len(entries) >= snapshotEntries && historyBoundary(entry)
			}
		}
		if page.Next != nil {
			cursor = *page.Next
			continue
		}
		if head != 0 && head <= active.tail && *query.MaxEntryID == tail {
			// A compaction may retain entries from before the previous tail.
			query.MinEntryID = new(max(head, active.from))
			query.MaxEntryID = new(active.tail)
			cursor = nil
			continue
		}
		break
	}
	slices.Reverse(entries)
	if head == 0 {
		entries = append(active.entries, entries...)
	}
	active.entries, active.tail = entries, tail
	return nil
}

func projectView(view harness.ConversationView, ref Ref, hideToolArguments func(string) bool) (Event, error) {
	p := projection{entries: view.Entries, hideToolArguments: hideToolArguments}
	if doc, ok := view.Docs.Get("pi.live"); ok {
		live, err := durable.FromJSONValue[harness.LiveState](doc)
		if err != nil {
			return Event{}, fmt.Errorf("native live state: %w", err)
		}
		p.live = live
	}
	if doc, ok := view.Docs.Get("pi.inbox"); ok {
		inbox, err := durable.FromJSONValue[harness.InboxState](doc)
		if err != nil {
			return Event{}, fmt.Errorf("native inbox: %w", err)
		}
		p.inbox = inbox.Items
	}
	event := p.event()
	if ref.ID != 0 && p.live.Run != nil {
		event.RunTarget = runTargetPrefix(ref) + strconv.FormatInt(int64(p.live.Run.TaskID), 10)
	}
	return event, nil
}
