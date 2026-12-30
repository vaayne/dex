package server

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/change"
)

func (h *handler) StreamChanges(ctx context.Context, _ api.StreamChangesRequestObject) (api.StreamChangesResponseObject, error) {
	return changeStream{ctx: ctx, broker: h.Changes}, nil
}

type changeStream struct {
	ctx    context.Context
	broker *change.Broker
}

const changeCoalesceWindow = 150 * time.Millisecond

func (s changeStream) VisitStreamChangesResponse(w http.ResponseWriter) error {
	wake, drain, cancel := s.broker.Subscribe()
	defer cancel()

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("X-Accel-Buffering", "no")
	send := func(frame string) error {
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
	for {
		select {
		case <-s.ctx.Done():
			return nil
		case <-tick.C:
			if err := send(": keepalive\n\n"); err != nil {
				return err
			}
		case <-wake:
			timer := time.NewTimer(changeCoalesceWindow)
			select {
			case <-s.ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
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
