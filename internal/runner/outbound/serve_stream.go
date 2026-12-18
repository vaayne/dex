package outbound

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/sourcegraph/jsonrpc2"
)

const streamDialTimeout = 3 * time.Second

// agentStream is one forwarded connection to a Runner loopback VNC port. A
// writer goroutine owns writes so the read loop never blocks on a slow peer.
type agentStream struct {
	conn  net.Conn
	queue chan []byte
	done  chan struct{}
	once  sync.Once
}

func (s *agentStream) close() {
	s.once.Do(func() {
		close(s.done)
		if s.conn != nil {
			_ = s.conn.Close()
		}
	})
}

func (s *agentStream) writeLoop() {
	for {
		select {
		case <-s.done:
			return
		case data := <-s.queue:
			_ = s.conn.SetWriteDeadline(time.Now().Add(messageTimeout))
			if _, err := s.conn.Write(data); err != nil {
				s.close()
				return
			}
		}
	}
}

// openAgentStream reserves the stream slot, dials the loopback VNC port, and
// pumps bytes from the VNC server back to Dex as notifications until either
// side ends. Reserving first keeps a flood of dials from churning loopback
// connections past the stream limit.
func (m *machine) openAgentStream(sessionCtx context.Context, conn *jsonrpc2.Conn, params StreamOpenParams) error {
	if !desktopSupported() {
		return errors.New("remote desktop is not supported on this platform")
	}
	if !validVNCPort(params.Port) {
		return errors.New("remote desktop port is outside the VNC display range")
	}
	if params.Stream == 0 {
		return errors.New("missing stream ID")
	}
	stream := &agentStream{queue: make(chan []byte, maxStreamChunks), done: make(chan struct{})}
	m.mu.Lock()
	if m.streams == nil {
		m.streams = make(map[uint64]*agentStream)
	}
	if _, exists := m.streams[params.Stream]; exists || len(m.streams) >= maxStreamsPerClient {
		m.mu.Unlock()
		return errors.New("stream ID already in use or too many streams")
	}
	m.streams[params.Stream] = stream
	m.mu.Unlock()
	dialCtx, cancel := context.WithTimeout(sessionCtx, streamDialTimeout)
	defer cancel()
	dialer := net.Dialer{}
	target, err := dialer.DialContext(dialCtx, "tcp", vncAddress(params.Port))
	if err != nil {
		m.dropStream(params.Stream, stream)
		stream.close()
		return err
	}
	m.mu.Lock()
	registered := m.streams[params.Stream] == stream
	if registered {
		stream.conn = target
	}
	m.mu.Unlock()
	if !registered {
		_ = target.Close()
		stream.close()
		return errors.New("stream closed while dialing")
	}
	m.streamWg.Go(stream.writeLoop)
	m.pumpWg.Go(func() { m.pumpAgentStream(sessionCtx, conn, params.Stream, stream) })
	return nil
}

func (m *machine) dropStream(id uint64, stream *agentStream) {
	m.mu.Lock()
	if m.streams[id] == stream {
		delete(m.streams, id)
	}
	m.mu.Unlock()
}

func (m *machine) pumpAgentStream(ctx context.Context, conn *jsonrpc2.Conn, id uint64, stream *agentStream) {
	defer func() {
		m.mu.Lock()
		if m.streams[id] == stream {
			delete(m.streams, id)
		}
		m.mu.Unlock()
		stream.close()
		if ctx.Err() == nil {
			_ = conn.Notify(ctx, MethodStreamClose, StreamCloseParams{Tag: id, Reason: "closed"})
		}
	}()
	buf := make([]byte, streamChunkBytes)
	for {
		_ = stream.conn.SetReadDeadline(time.Now().Add(messageTimeout))
		n, err := stream.conn.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			if nerr := conn.Notify(ctx, MethodStreamData, StreamDataParams{Tag: id, Data: chunk}); nerr != nil {
				return
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return
			}
			// A read deadline only bounds a stalled peer; keep waiting on it
			// while the stream and the session are alive.
			if netErr, ok := errors.AsType[net.Error](err); ok && netErr.Timeout() {
				select {
				case <-stream.done:
					return
				case <-ctx.Done():
					return
				default:
					continue
				}
			}
			return
		}
	}
}

// handleStreamNotification applies one stream-data or stream-close
// notification from Dex. It never blocks the read loop on the VNC socket.
func (m *machine) handleStreamNotification(req *jsonrpc2.Request) {
	switch req.Method {
	case MethodStreamData:
		var params StreamDataParams
		if req.Params == nil || decode(req.Params, &params) != nil || params.Tag == 0 {
			return
		}
		m.mu.Lock()
		stream := m.streams[params.Tag]
		m.mu.Unlock()
		if stream == nil {
			return
		}
		if len(params.Data) > streamChunkBytes {
			m.dropStream(params.Tag, stream)
			stream.close()
			return
		}
		select {
		case stream.queue <- params.Data:
		case <-stream.done:
		default:
			m.mu.Lock()
			if m.streams[params.Tag] == stream {
				delete(m.streams, params.Tag)
			}
			m.mu.Unlock()
			stream.close()
		}
	case MethodStreamClose:
		var params StreamCloseParams
		if req.Params == nil || decode(req.Params, &params) != nil || params.Tag == 0 {
			return
		}
		m.mu.Lock()
		stream := m.streams[params.Tag]
		if stream != nil {
			delete(m.streams, params.Tag)
		}
		m.mu.Unlock()
		if stream != nil {
			stream.close()
		}
	}
}

func (m *machine) closeStreams() {
	m.mu.Lock()
	streams := m.streams
	m.streams = nil
	m.mu.Unlock()
	for _, stream := range streams {
		stream.close()
	}
	m.streamWg.Wait()
	m.pumpWg.Wait()
}
