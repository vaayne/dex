package outbound

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"time"
	"uuid"

	"github.com/sourcegraph/jsonrpc2"
)

const CapPreview = "loopback-preview-v2"
const MaxPreviews = 16
const maxStreams = 32
const chunkSize = 32 << 10

// Each reader waits for the remote write before it reads another chunk.
type previewFrame struct {
	ID     string
	Stream string
	Op     string
	Port   int
	Data   []byte
}

func (f previewFrame) call(ctx context.Context, c *jsonrpc2.Conn, result any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return c.Call(ctx, CapPreview, f, result)
}

func replyPreview(ctx context.Context, c *jsonrpc2.Conn, req *jsonrpc2.Request, port int, err error) {
	if err != nil {
		_ = c.ReplyWithError(ctx, req.ID, &jsonrpc2.Error{Code: -32000, Message: "preview connection failed"})
		return
	}
	_ = c.Reply(ctx, req.ID, port)
}

// Preview binds both directions to these two admitted clients for its lifetime.
type Preview struct {
	id             string
	source, target *Client
	mu             sync.Mutex
	// A nil value means both directions are open. Otherwise the client sent EOF.
	streams map[string]*Client
}

func NewPreview(id string, source, target *Client) *Preview {
	return &Preview{id: id, source: source, target: target}
}

func (p *Preview) Listen(ctx context.Context) (int, error) {
	var port int
	err := (previewFrame{ID: p.id, Op: "listen"}).call(ctx, p.target.conn, &port)
	if err != nil || port < 1 || port > 65535 {
		return 0, errors.New("cannot bind the target loopback port")
	}
	return port, nil
}

func (p *Preview) Start(ctx context.Context, port int) error {
	if err := (previewFrame{ID: p.id, Op: "source", Port: port}).call(ctx, p.source.conn, nil); err != nil {
		return err
	}
	p.streams = make(map[string]*Client)
	p.source.previews.Store(p.id, p)
	p.target.previews.Store(p.id, p)
	return nil
}

func (p *Preview) Close(ctx context.Context) {
	var wg sync.WaitGroup
	for _, c := range []*Client{p.target, p.source} {
		c.previews.Delete(p.id)
		wg.Go(func() {
			select {
			case <-c.Done():
				return
			default:
			}
			// A lost stop reply leaves ownership uncertain. End that session.
			if err := (previewFrame{ID: p.id, Op: "stop"}).call(context.WithoutCancel(ctx), c.conn, nil); err != nil {
				c.Close()
			}
		})
	}
	wg.Wait()
}

func (c *Client) relayPreview(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) {
	if req.Notif {
		return
	}
	select {
	case c.previewSlots <- struct{}{}:
	default:
		// Bound work even when a peer ignores flow control.
		_ = conn.Close()
		return
	}
	var f previewFrame
	go func() {
		defer func() { <-c.previewSlots }()
		err := errProtocol
		if req.Params != nil && len(*req.Params) <= 2*chunkSize && decode(req.Params, &f) == nil && len(f.Data) <= chunkSize && len(f.Stream) == 36 {
			if v, ok := c.previews.Load(f.ID); ok {
				p := v.(*Preview) //nolint:forcetypeassert // Start only stores *Preview values.
				err = p.forward(ctx, c, f)
			}
		}
		replyPreview(ctx, conn, req, 0, err)
	}()
}

func (p *Preview) forward(ctx context.Context, from *Client, f previewFrame) error {
	to := p.source
	if from == p.source {
		to = p.target
	}
	p.mu.Lock()
	ended, active := p.streams[f.Stream]
	switch {
	case f.Op == "open" && from == p.target && !active && len(p.streams) < maxStreams:
		p.streams[f.Stream] = nil
	case f.Op == "close" && active:
		delete(p.streams, f.Stream)
	case f.Op == "eof" && active && ended != from:
		if ended == nil {
			p.streams[f.Stream] = from
		} else {
			delete(p.streams, f.Stream)
		}
	case f.Op == "data" && active && ended != from && len(f.Data) > 0:
	default:
		p.mu.Unlock()
		return errProtocol
	}
	p.mu.Unlock()
	// Never relay a port from a peer. Only Start can set the source port.
	f.Port = 0
	err := f.call(ctx, to.conn, nil)
	if err != nil && f.Op == "open" {
		p.mu.Lock()
		delete(p.streams, f.Stream)
		p.mu.Unlock()
	}
	return err
}

type previewEndpoints struct {
	mu       sync.Mutex
	sessions map[string]*endpoint
}

type endpoint struct {
	ctx      context.Context
	cancel   context.CancelFunc
	listener net.Listener
	address  string
	streams  map[string]*previewStream
}

type previewStream struct {
	net.Conn
	halfClosed bool
}

// Both the local reader and the remote sender report EOF once under m.mu.
func (e *endpoint) endDirection(id string, s *previewStream) {
	if s.halfClosed {
		delete(e.streams, id)
		_ = s.Close()
	} else {
		s.halfClosed = true
	}
}

func (e *endpoint) close() {
	e.cancel()
	if e.listener != nil {
		_ = e.listener.Close()
	}
	for _, s := range e.streams {
		if s != nil {
			_ = s.Close()
		}
	}
}

func (m *previewEndpoints) shutdown() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.sessions {
		e.close()
	}
	m.sessions = nil
}

func loopback(port int) string { return "127.0.0.1:" + strconv.Itoa(port) }

// Register setup and stop in wire order. Only dial and write can wait on a peer.
func (m *previewEndpoints) handle(ctx context.Context, c *jsonrpc2.Conn, req *jsonrpc2.Request) {
	if req.Notif {
		return
	}
	var f previewFrame
	if decode(req.Params, &f) != nil {
		go replyPreview(ctx, c, req, 0, errProtocol)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions == nil {
		return
	}
	e := m.sessions[f.ID]
	var err error
	var port int
	switch f.Op {
	case "source", "listen":
		if e != nil {
			err = errProtocol
			break
		}
		e = &endpoint{streams: make(map[string]*previewStream)}
		if f.Op == "listen" {
			e.listener, err = (&net.ListenConfig{}).Listen(ctx, "tcp4", loopback(0))
			if err != nil {
				break
			}
			port = e.listener.Addr().(*net.TCPAddr).Port //nolint:forcetypeassert // Listen uses tcp4.
		} else {
			e.address = loopback(f.Port)
		}
		e.ctx, e.cancel = context.WithCancel(ctx)
		m.sessions[f.ID] = e
		if e.listener != nil {
			go m.accept(c, f.ID, e)
		}
	case "stop":
		if e != nil {
			delete(m.sessions, f.ID)
			e.close()
		}
	default:
		if e == nil {
			err = errProtocol
			break
		}
		s, exists := e.streams[f.Stream]
		switch {
		case f.Op == "open" && e.listener == nil && !exists && len(e.streams) < maxStreams:
			e.streams[f.Stream] = nil
			go m.dial(c, req, e, f)
			return
		case f.Op == "close":
			delete(e.streams, f.Stream)
			if s != nil {
				_ = s.Close()
			}
		case f.Op == "eof" && s != nil:
			err = s.Conn.(*net.TCPConn).CloseWrite() //nolint:forcetypeassert // Only tcp4 connections enter the stream table.
			if err != nil {
				delete(e.streams, f.Stream)
				_ = s.Close()
			} else {
				e.endDirection(f.Stream, s)
			}
		case f.Op == "data" && s != nil:
			go func() {
				_ = s.SetWriteDeadline(time.Now().Add(15 * time.Second))
				_, err := s.Write(f.Data)
				replyPreview(ctx, c, req, 0, err)
			}()
			return
		default:
			err = errProtocol
		}
	}
	go replyPreview(ctx, c, req, port, err)
}

func (m *previewEndpoints) dial(c *jsonrpc2.Conn, req *jsonrpc2.Request, e *endpoint, f previewFrame) {
	s, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(e.ctx, "tcp4", e.address)
	m.mu.Lock()
	if _, ok := e.streams[f.Stream]; !ok || e.ctx.Err() != nil {
		if s != nil {
			_ = s.Close()
		}
		err = errProtocol
	}
	if err != nil {
		delete(e.streams, f.Stream)
	} else {
		e.streams[f.Stream] = &previewStream{Conn: s}
	}
	m.mu.Unlock()
	replyPreview(e.ctx, c, req, 0, err)
	if err == nil {
		m.read(c, e, s, f)
	}
}

func (m *previewEndpoints) accept(c *jsonrpc2.Conn, id string, e *endpoint) {
	for {
		s, err := e.listener.Accept()
		if err != nil {
			return
		}
		f := previewFrame{ID: id, Stream: uuid.NewV4().String(), Op: "open"}
		m.mu.Lock()
		if len(e.streams) >= maxStreams || e.ctx.Err() != nil {
			m.mu.Unlock()
			_ = s.Close()
			continue
		}
		e.streams[f.Stream] = &previewStream{Conn: s}
		m.mu.Unlock()
		go func() {
			if f.call(e.ctx, c, nil) == nil {
				m.read(c, e, s, f)
			} else {
				m.finish(c, e, s, f)
			}
		}()
	}
}

func (m *previewEndpoints) read(c *jsonrpc2.Conn, e *endpoint, s net.Conn, f previewFrame) {
	buf := make([]byte, chunkSize)
	f.Op = "data"
	for {
		n, err := s.Read(buf)
		f.Data = buf[:n]
		if n > 0 && f.call(e.ctx, c, nil) != nil {
			break
		}
		if errors.Is(err, io.EOF) {
			f.Op = "eof"
			f.Data = nil
			if f.call(e.ctx, c, nil) == nil {
				m.mu.Lock()
				if stream := e.streams[f.Stream]; stream != nil {
					e.endDirection(f.Stream, stream)
				}
				m.mu.Unlock()
				return
			}
		}
		if err != nil {
			break
		}
	}
	m.finish(c, e, s, f)
}

func (m *previewEndpoints) finish(c *jsonrpc2.Conn, e *endpoint, s net.Conn, f previewFrame) {
	_ = s.Close()
	m.mu.Lock()
	_, ok := e.streams[f.Stream]
	delete(e.streams, f.Stream)
	m.mu.Unlock()
	if ok && e.ctx.Err() == nil {
		f.Op = "close"
		f.Data = nil
		_ = f.call(e.ctx, c, nil)
	}
}
