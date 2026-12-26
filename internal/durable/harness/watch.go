package harness

import (
	"context"
	"reflect"

	"github.com/vaayne/dex/internal/durable"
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
	value, changed, err := c.view(ctx)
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
		for {
			if err := c.h.wait(ctx, changed); err != nil {
				return
			}
			next, notification, err := c.view(ctx)
			if err != nil {
				return
			}
			changed = notification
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

func (c *conversation) view(ctx context.Context) (view ConversationView, changed <-chan struct{}, err error) {
	err = c.h.session.ReadView(ctx, func(read durable.DocumentReader) error {
		changed = c.h.change()
		page, err := c.Entries(ctx, durable.EntryQuery{Order: new(durable.ScanDescending)}, 1, nil)
		if err != nil {
			return err
		}
		view.Entries = page.Items
		view.Docs = NewOrderedMap[durable.JSONObject]()
		live, err := durable.Snapshot(ctx, read, LiveDoc, c.id)
		if err != nil {
			return err
		}
		if live != nil {
			value, err := durable.ToJSONObject(live)
			if err != nil {
				return err
			}
			view.Docs.Set("pi.live", value)
		}
		inbox, err := durable.Snapshot(ctx, read, InboxDoc, c.id)
		if err != nil {
			return err
		}
		if inbox != nil {
			value, err := durable.ToJSONObject(inbox)
			if err != nil {
				return err
			}
			view.Docs.Set("pi.inbox", value)
		}
		return nil
	})
	return view, changed, err
}
