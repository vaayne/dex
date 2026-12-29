package harness

import (
	"context"
	"reflect"

	"github.com/vaayne/dex/harness/durable"
)

type WatchOptions struct{}

type ConversationView struct {
	Entries []durable.EntryRecord
	Docs    *OrderedMap[durable.JSONObject]
}

type ConversationWatch struct {
	Snapshot ConversationView
	Changes  <-chan ConversationView
	cancel   context.CancelFunc
	closed   <-chan struct{}
}

func (w *ConversationWatch) Close() {
	w.cancel()
	<-w.closed
}

func (c *conversation) Watch(ctx context.Context, _ *WatchOptions) (*ConversationWatch, error) {
	ctx, cancel := context.WithCancel(ctx)
	value, changed, entryRev, err := c.view(ctx, 0, nil)
	if err != nil {
		cancel()
		return nil, err
	}
	views := make(chan ConversationView)
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		defer close(views)
		defer cancel()
		lastEntries := value.Entries
		for {
			if err := c.h.wait(ctx, changed); err != nil {
				return
			}
			next, notification, nextEntryRev, err := c.view(ctx, entryRev, lastEntries)
			if err != nil {
				return
			}
			changed = notification
			entryRev = nextEntryRev
			lastEntries = next.Entries
			if reflect.DeepEqual(value, next) {
				continue
			}
			select {
			case <-ctx.Done():
				return
			case <-c.h.ctx.Done():
				return
			case views <- next:
				value = next
			}
		}
	}()
	return &ConversationWatch{Snapshot: value, Changes: views, cancel: cancel, closed: closed}, nil
}

func (c *conversation) view(ctx context.Context, lastEntryRev uint64, lastEntries []durable.EntryRecord) (view ConversationView, changed <-chan struct{}, entryRev uint64, err error) {
	err = c.h.session.ReadView(ctx, func(read durable.DocumentReader) error {
		changed = c.h.convChange(c.id)
		entryRev = c.h.entryRev(c.id)
		if lastEntries == nil || entryRev != lastEntryRev {
			page, err := c.Entries(ctx, durable.EntryQuery{Order: new(durable.ScanDescending)}, 1, nil)
			if err != nil {
				return err
			}
			if page.Items == nil {
				view.Entries = []durable.EntryRecord{}
			} else {
				view.Entries = page.Items
			}
		} else {
			view.Entries = lastEntries
		}
		view.Docs = NewOrderedMap[durable.JSONObject]()
		live, err := durable.SnapshotObject(ctx, read, LiveDoc, c.id)
		if err != nil {
			return err
		}
		if live != nil {
			view.Docs.Set("pi.live", live)
		}
		inbox, err := durable.SnapshotObject(ctx, read, InboxDoc, c.id)
		if err != nil {
			return err
		}
		if inbox != nil {
			view.Docs.Set("pi.inbox", inbox)
		}
		return nil
	})
	return view, changed, entryRev, err
}
