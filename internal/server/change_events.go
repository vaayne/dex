package server

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"time"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/change"
)

func (h *handler) StreamChanges(ctx context.Context, _ api.StreamChangesRequestObject) (api.StreamChangesResponseObject, error) {
	user := accountID(ctx)
	verify, ok := ctx.Value(streamCheckKey{}).(func(context.Context) error)
	if user != "" && !ok {
		return nil, account.ErrDenied
	}
	return changeStream{ctx: ctx, broker: h.Changes, user: user, verify: verify}, nil
}

type changeStream struct {
	ctx    context.Context
	broker *change.Broker
	user   string
	verify func(context.Context) error
}

func (s changeStream) VisitStreamChangesResponse(w http.ResponseWriter) error {
	wake, drain, cancel := s.broker.SubscribeFor(s.user)
	defer cancel()

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("X-Accel-Buffering", "no")
	send := func(frame string) error {
		if s.verify != nil {
			if err := s.verify(s.ctx); err != nil {
				return err
			}
		}
		_ = rc.SetWriteDeadline(time.Now().Add(15 * time.Second))
		if _, err := fmt.Fprint(w, frame); err != nil {
			return err
		}
		return rc.Flush()
	}
	defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	if err := send("event: ready\ndata: {}\n\n"); err != nil {
		return err
	}
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	var revalidate <-chan time.Time
	if s.verify != nil {
		authTick := time.NewTicker(time.Second)
		defer authTick.Stop()
		revalidate = authTick.C
	}
	for {
		select {
		case <-s.ctx.Done():
			return nil
		case <-revalidate:
			if s.verify(s.ctx) != nil {
				return nil
			}
		case <-tick.C:
			if err := send(": keepalive\n\n"); err != nil {
				return err
			}
		case <-wake:
			topics := drain()
			if len(topics) == 0 {
				continue
			}
			data, err := json.Marshal(struct {
				Topics []change.Topic `json:"topics"`
			}{Topics: topics})
			if err != nil {
				return err
			}
			if err := send(fmt.Sprintf("event: invalidate\ndata: %s\n\n", data)); err != nil {
				return err
			}
		}
	}
}
