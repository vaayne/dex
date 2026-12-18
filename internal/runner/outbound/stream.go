package outbound

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"
)

const (
	// streamChunkBytes bounds one stream-data notification on the agent side.
	streamChunkBytes = 16 << 10
	// Bounded queues keep a fast Runner from buffering unboundedly behind a
	// slow browser; overflow ends only that stream.
	maxStreamChunks = 64
	// maxStreamsPerClient bounds concurrent desktop views on one session.
	maxStreamsPerClient = 4
	// streamCloseTimeout bounds the best-effort close notification. Closing must
	// stay fast even when the Runner is slow to answer.
	streamCloseTimeout = 3 * time.Second
)

// ErrStreamUnsupported reports an agent too old to forward a desktop stream.
var ErrStreamUnsupported = errors.New("the machine agent does not support remote desktop streaming; update dex-agent")

// ErrStreamLimit reports too many concurrent streams on one session.
var ErrStreamLimit = errors.New("too many remote desktop streams on this machine session")

// DesktopStatus asks the machine for its live desktop status.
func (c *Client) DesktopStatus(ctx context.Context) (Desktop, error) {
	var status Desktop
	if !c.Info().HasCapability(CapPortStream) {
		return Desktop{Hint: "Update dex-agent on this Runner to enable remote desktop."}, nil
	}
	if err := c.Call(ctx, MethodDesktopStatus, &PathParams{}, &status); err != nil {
		return Desktop{}, err
	}
	return status, nil
}

// PortStream is one forwarded byte stream between Dex and a Runner loopback VNC
// port. Recv yields chunks in arrival order; Send writes one chunk. Safe for
// one concurrent sender and one concurrent receiver.
type PortStream struct {
	client   *Client
	id       uint64
	incoming chan []byte
	done     chan struct{}
	// doneOnce guards closing done. notifyOnce guards sending the close
	// notification. They must stay separate: a peer-initiated end signals done
	// locally, and must not swallow a later Close notification.
	doneOnce   sync.Once
	notifyOnce sync.Once
}

// OpenStream dials a loopback VNC port on the Runner and returns the stream.
// The port must be in the VNC display range (5900-5999).
func (c *Client) OpenStream(ctx context.Context, port int) (*PortStream, error) {
	if !validVNCPort(port) {
		return nil, errors.New("remote desktop port is outside the VNC display range")
	}
	if !c.Info().HasCapability(CapPortStream) {
		return nil, ErrStreamUnsupported
	}
	id := c.nextID.Add(1)
	stream := &PortStream{
		client:   c,
		id:       id,
		incoming: make(chan []byte, maxStreamChunks),
		done:     make(chan struct{}),
	}
	c.mu.Lock()
	if len(c.streams) >= maxStreamsPerClient {
		c.mu.Unlock()
		return nil, ErrStreamLimit
	}
	c.streams[id] = stream
	c.mu.Unlock()
	if err := c.Call(ctx, MethodStreamOpen, &StreamOpenParams{Stream: id, Port: port}, nil); err != nil {
		stream.closeLocal()
		// Tell the Runner the stream is gone even though the open failed; the
		// agent may have registered it before the failure reached us.
		go func() { _ = stream.Close(ctx) }()
		return nil, err
	}
	return stream, nil
}

// Send carries bytes toward the Runner VNC server, chunked to the wire limit.
func (s *PortStream) Send(ctx context.Context, data []byte) error {
	for len(data) > 0 {
		chunk := data

		if len(chunk) > streamChunkBytes {
			chunk = chunk[:streamChunkBytes]
		}
		select {
		case <-s.client.Done():
			return ErrOffline
		case <-s.done:
			return io.EOF
		default:
		}
		sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageTimeout)
		err := s.client.conn.Notify(sendCtx, MethodStreamData, StreamDataParams{Tag: s.id, Data: chunk})
		cancel()
		if err != nil {
			if errors.Is(err, errStreamWrite) {
				s.client.Close()
				return errors.Join(ErrUnknown, err)
			}
			return err
		}
		data = data[len(chunk):]
	}
	return nil
}

// Recv returns the next chunk from the Runner, io.EOF when the stream ends.
// Chunks that already arrived are drained before EOF is reported.
func (s *PortStream) Recv(ctx context.Context) ([]byte, error) {
	select {
	case data := <-s.incoming:
		return data, nil
	default:
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.client.Done():
		select {
		case data := <-s.incoming:
			return data, nil
		default:
			return nil, io.EOF
		}
	case data := <-s.incoming:
		return data, nil
	case <-s.done:
		select {
		case data := <-s.incoming:
			return data, nil
		default:
			return nil, io.EOF
		}
	}
}

// Close ends the stream on both sides. It is idempotent.
func (s *PortStream) Close(ctx context.Context) error {
	s.closeLocal()
	var err error

	s.notifyOnce.Do(func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), streamCloseTimeout)
		defer cancel()
		err = s.client.conn.Notify(closeCtx, MethodStreamClose, StreamCloseParams{Tag: s.id})
	})
	return err
}

// closeLocal ends the stream locally without notifying the Runner.
func (s *PortStream) closeLocal() {
	s.client.removeStream(s.id)
	s.doneOnce.Do(func() { close(s.done) })
}

func (c *Client) removeStream(id uint64) {
	c.mu.Lock()
	delete(c.streams, id)
	c.mu.Unlock()
}

// deliverStream routes one agent notification to its stream without blocking
// the read loop. A full queue or an oversized chunk ends only that stream;
// the close notification goes out asynchronously so the read loop never waits
// on the socket.
func (c *Client) deliverStream(ctx context.Context, params StreamDataParams) {
	c.mu.Lock()
	stream := c.streams[params.Tag]
	c.mu.Unlock()
	if stream == nil {
		return
	}
	if len(params.Data) > streamChunkBytes {
		stream.closeLocal()
		go func() { _ = stream.Close(ctx) }()
		return
	}
	select {
	case stream.incoming <- params.Data:
	default:
		stream.closeLocal()
		go func() { _ = stream.Close(ctx) }()
	}
}

// endStream closes a stream the Runner ended. No notification goes back:
// the Runner already knows.
func (c *Client) endStream(id uint64) {
	c.mu.Lock()
	stream := c.streams[id]
	delete(c.streams, id)
	c.mu.Unlock()
	if stream != nil {
		stream.doneOnce.Do(func() { close(stream.done) })
	}
}
