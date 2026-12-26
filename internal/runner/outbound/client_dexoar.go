package outbound

import (
	"context"
	jsonv1 "encoding/json"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"sync"
	"uuid"

	"github.com/sourcegraph/jsonrpc2"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/durable/env"
)

const maxRemoteDexOAREvents = 256

// ErrDexOARUnsupported reports that the connected dex-agent does not advertise dex-oar support.
var ErrDexOARUnsupported = errors.New("update dex-agent to use dex-oar")

// DexOAR returns a typed dex-oar API backed by this remote Runner connection.
func (c *Client) DexOAR() *dexoar.API {
	return dexoar.NewAPI(&remoteDexOAR{client: c})
}

type remoteDexOAR struct {
	client *Client
}

func (r *remoteDexOAR) Call(ctx context.Context, method string, params, out any) error {
	if !r.client.Info().HasCapability(CapDexOAR) {
		return ErrDexOARUnsupported
	}
	var rawParams jsonv1.RawMessage
	if params != nil {
		data, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("marshal dex-oar %s params: %w", method, err)
		}
		rawParams = jsonv1.RawMessage(data)
	}
	var res DexOARCallResult
	err := r.client.Call(ctx, MethodDexOARCall, &DexOARCallParams{
		Method: method,
		Params: rawParams,
	}, &res)
	if err != nil {
		if fileErr, ok := errors.AsType[*env.FileError](err); ok {
			switch string(fileErr.Code) {
			case CodeDexOARNodeNotFound:
				return errors.Join(dexoar.ErrNodeNotFound, err)
			case CodeDexOARNodeUnsupported:
				return errors.Join(dexoar.ErrNodeUnsupported, err)
			}
		}
		return err
	}
	if res.Error != nil {
		return &dexoar.RPCError{
			Code:    res.Error.Code,
			Message: res.Error.Message,
			Data:    res.Error.Data,
		}
	}
	if out != nil && len(res.Result) > 0 {
		if err := json.Unmarshal(res.Result, out); err != nil {
			return fmt.Errorf("decode dex-oar %s result: %w", method, err)
		}
	}
	return nil
}

func (r *remoteDexOAR) Subscribe(handleID string, onEvent func(dexoar.SessionEvent)) func() {
	r.client.registerDexOARStream(handleID, onEvent)
	return func() {
		r.client.removeDexOARStream(handleID)
	}
}

func (r *remoteDexOAR) OpenSession(ctx context.Context, params dexoar.OpenParams, onEvent func(dexoar.SessionEvent)) (dexoar.OpenResult, error) {
	if params.HandleID == "" {
		params.HandleID = uuid.NewV4().String()
	}
	var unsub func()
	if onEvent != nil {
		unsub = r.Subscribe(params.HandleID, onEvent)
	}
	var res dexoar.OpenResult
	if err := r.Call(ctx, "session.open", params, &res); err != nil {
		if unsub != nil {
			unsub()
		}
		return dexoar.OpenResult{}, err
	}
	return res, nil
}

func (r *remoteDexOAR) CloseSession(ctx context.Context, handleID string) error {
	defer r.client.removeDexOARStream(handleID)
	params := struct {
		HandleID string `json:"handleId"`
	}{HandleID: handleID}
	return r.Call(ctx, "session.close", params, nil)
}

type oarSessionStream struct {
	mu     sync.Mutex
	closed bool
	ch     chan dexoar.SessionEvent
}

func (s *oarSessionStream) send(ev dexoar.SessionEvent) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return true
	}
	select {
	case s.ch <- ev:
		return true
	default:
		return false
	}
}

func (s *oarSessionStream) close() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.ch)
	}
	s.mu.Unlock()
}

func (c *Client) registerDexOARStream(handleID string, onEvent func(dexoar.SessionEvent)) {
	stream := &oarSessionStream{ch: make(chan dexoar.SessionEvent, maxRemoteDexOAREvents)}
	c.oarMu.Lock()
	prev := c.oarListeners[handleID]
	c.oarListeners[handleID] = stream
	c.oarMu.Unlock()
	if prev != nil {
		prev.close()
	}
	go func() {
		for ev := range stream.ch {
			onEvent(ev)
		}
		// Deliver the disconnect in stream order, after any queued terminal event.
		select {
		case <-c.done:
			onEvent(dexoar.SessionEvent{HandleID: handleID, Disconnected: true})
		default:
		}
	}()
}

func (c *Client) removeDexOARStream(handleID string) {
	c.oarMu.Lock()
	stream := c.oarListeners[handleID]
	delete(c.oarListeners, handleID)
	c.oarMu.Unlock()
	if stream != nil {
		stream.close()
	}
}

func (c *Client) closeAllDexOARStreams() {
	c.oarMu.Lock()
	streams := make([]*oarSessionStream, 0, len(c.oarListeners))
	for id, stream := range c.oarListeners {
		streams = append(streams, stream)
		delete(c.oarListeners, id)
	}
	c.oarMu.Unlock()
	for _, stream := range streams {
		stream.close()
	}
}

func (c *Client) handleDexOAREvent(req *jsonrpc2.Request) {
	if !req.Notif || req.Params == nil {
		return
	}
	var params DexOAREventParams
	if err := decode(req.Params, &params); err != nil || params.HandleID == "" {
		return
	}
	c.oarMu.Lock()
	stream := c.oarListeners[params.HandleID]
	c.oarMu.Unlock()
	if stream == nil {
		return
	}
	ev := dexoar.SessionEvent{
		HandleID:  params.HandleID,
		SessionID: params.SessionID,
		Event:     params.Event,
	}
	if !stream.send(ev) {
		c.Close()
	}
}
