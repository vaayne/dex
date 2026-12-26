package engine

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"

	"github.com/vaayne/dex/internal/durable"
	"github.com/vaayne/dex/internal/durable/harness"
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
	conversation, err := a.conversation(ctx, ref)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	native, err := conversation.Watch(ctx, nil)
	if err != nil {
		cancel()
		return nil, err
	}
	active := activeContext{ref: ref, hideToolArguments: a.config.HideToolArguments}
	current, err := active.project(ctx, conversation, native.Snapshot)
	if err != nil {
		cancel()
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
		defer cancel()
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
			context, err := conversation.Context(ctx, &durable.ContextOptions{At: &tail})
			if err != nil {
				return Event{}, err
			}
			entries := context.Entries
			if active.tail == 0 {
				active.from = windowStart(entries)
			}
			if active.from > 0 {
				entries = slices.DeleteFunc(entries, func(e durable.EntryRecord) bool { return e.ID < active.from })
			}
			active.tail, active.entries = tail, entries
		}
	}
	view.Entries = active.entries
	event, err := projectView(view, active.ref, active.hideToolArguments)
	event.HistoryBefore = max(event.HistoryBefore, int64(active.from))
	return event, err
}

// windowStart returns the first entry of the last snapshotTurns turns, or 0 when the context has
// no more turns. When those turns hold more than snapshotEntries entries, the window starts at the
// history boundary before the cap, so a tool result keeps its call.
func windowStart(entries []durable.EntryRecord) durable.EntryID {
	sorted := slices.SortedFunc(slices.Values(entries), func(a, b durable.EntryRecord) int { return cmp.Compare(a.ID, b.ID) })
	start, turns := 0, 0
	for i := len(sorted) - 1; i > 0 && turns < snapshotTurns; i-- {
		if turnStart(sorted[i]) {
			start, turns = i, turns+1
		}
	}
	if turns < snapshotTurns {
		start = 0
	}
	if len(sorted)-start > snapshotEntries {
		start = len(sorted) - snapshotEntries
		for start > 0 && !historyBoundary(sorted[start]) {
			start--
		}
	}
	if start == 0 {
		return 0
	}
	return sorted[start].ID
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
