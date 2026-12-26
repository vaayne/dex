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

const CapPreview = "http-preview-v1"
const previewChunk = 32 << 10

// Only Dex starts requests. A stream has one outstanding read and one write.
// The session heartbeat detects a dead peer during an idle WebSocket read.
type previewFrame struct {
	ID   string
	Op   string
	Port int
	Data []byte
}

func (f previewFrame) call(ctx context.Context, c *jsonrpc2.Conn, out any) error {
	if f.Op != "read" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
	}
	return c.Call(ctx, CapPreview, f, out)
}

// DialPreview adapts a remote loopback socket to the HTTP transport. The pipe
// supplies deadlines and backpressure without opening another listening port.
func (c *Client) DialPreview(ctx context.Context, port int) (net.Conn, error) {
	if !c.info.HasCapability(CapPreview) {
		return nil, errors.New("upgrade dex-agent to preview this service")
	}
	id := uuid.NewV4().String()
	closeRemote := sync.OnceFunc(func() {
		if err := (previewFrame{ID: id, Op: "close"}).call(context.WithoutCancel(ctx), c.conn, nil); err != nil {
			c.Close()
		}
	})
	if err := (previewFrame{ID: id, Op: "open", Port: port}).call(ctx, c.conn, nil); err != nil {
		// Even a canceled open can reach the machine.
		closeRemote()
		return nil, err
	}
	local, pipe := net.Pipe()
	go func() {
		defer closeRemote()
		defer pipe.Close()
		buf := make([]byte, previewChunk)
		for {
			n, err := pipe.Read(buf)
			if err != nil {
				return
			}
			if (previewFrame{ID: id, Op: "write", Data: buf[:n]}).call(context.WithoutCancel(ctx), c.conn, nil) != nil {
				return
			}
		}
	}()
	go func() {
		defer pipe.Close()
		for {
			var data []byte
			if (previewFrame{ID: id, Op: "read"}).call(context.WithoutCancel(ctx), c.conn, &data) != nil || len(data) == 0 || len(data) > previewChunk {
				return
			}
			if _, err := pipe.Write(data); err != nil {
				return
			}
		}
	}()
	return &previewConn{Conn: local, closeRemote: closeRemote}, nil
}

// A write can be waiting for a machine reply when the HTTP transport closes.
// Interrupt the remote socket without waiting for the write timeout.
type previewConn struct {
	net.Conn
	closeRemote func()
}

func (c *previewConn) Close() error {
	err := c.Conn.Close()
	go c.closeRemote()
	return err
}

type previewSockets struct {
	mu      sync.Mutex
	sockets map[string]*previewSocket
	closed  bool
}
type previewSocket struct {
	cancel context.CancelFunc
	conn   net.Conn
}

func (s *previewSocket) close() {
	s.cancel()
	if s.conn != nil {
		_ = s.conn.Close()
	}
}
func (m *previewSockets) shutdown() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for _, s := range m.sockets {
		s.close()
	}
	clear(m.sockets)
}

// Register opens and remove closed sockets in wire order. Never wait for
// the network in the JSON-RPC receive loop.
func (m *previewSockets) handle(ctx context.Context, c *jsonrpc2.Conn, r *jsonrpc2.Request) {
	if r.Notif {
		return
	}
	reply := func(data []byte, err error) {
		if err != nil {
			_ = c.ReplyWithError(ctx, r.ID, &jsonrpc2.Error{Code: -32000, Message: "preview connection failed"})
			return
		}
		_ = c.Reply(ctx, r.ID, data)
	}
	var f previewFrame
	if r.Params == nil || len(*r.Params) > 2*previewChunk || decode(r.Params, &f) != nil || len(f.ID) != 36 {
		go reply(nil, errProtocol)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	s := m.sockets[f.ID]
	switch {
	case f.Op == "open" && s == nil && f.Port > 0 && f.Port <= 65535 && len(m.sockets) < 512:
		if m.sockets == nil {
			m.sockets = make(map[string]*previewSocket)
		}
		dial, cancel := context.WithCancel(ctx)
		s = &previewSocket{cancel: cancel}
		m.sockets[f.ID] = s
		go func() {
			conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(dial, "tcp4", "127.0.0.1:"+strconv.Itoa(f.Port))
			m.mu.Lock()
			switch {
			case m.sockets[f.ID] != s:
				if conn != nil {
					_ = conn.Close()
				}
				err = errProtocol
			case err != nil:
				delete(m.sockets, f.ID)
			default:
				s.conn = conn
			}
			m.mu.Unlock()
			cancel()
			reply(nil, err)
		}()
	case f.Op == "close":
		if s != nil {
			delete(m.sockets, f.ID)
			s.close()
		}
		go reply(nil, nil)
	case f.Op == "read" && s != nil && s.conn != nil:
		go func() {
			buf := make([]byte, previewChunk)
			n, err := s.conn.Read(buf)
			if n > 0 || errors.Is(err, io.EOF) {
				err = nil
			}
			reply(buf[:n], err)
		}()
	case f.Op == "write" && s != nil && s.conn != nil && len(f.Data) <= previewChunk:
		go func() {
			_ = s.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
			_, err := s.conn.Write(f.Data)
			reply(nil, err)
		}()
	default:
		go reply(nil, errProtocol)
	}
}
