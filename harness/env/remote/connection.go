// Package remote connects to a pi-env daemon over a host-provided byte stream.
package remote

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"sync"
	"time"
)

const (
	request byte = iota + 1
	result
	failure
	event
	cancel
	ping
	maxFrame = 16 << 20
)

type Object = map[string]any

type Reply struct {
	RequestID uint32
	Fields    Object
	Payload   []byte
}

type Error struct {
	Code, Message, Path string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

type frame struct {
	Reply
	kind byte
}

type requestState struct {
	messages chan frame
	done     chan struct{}
}

type Connection struct {
	stream  io.ReadWriteCloser
	info    Object
	done    chan struct{}
	stopped chan struct{}
	once    sync.Once
	writer  sync.Mutex
	mu      sync.Mutex
	next    uint32
	pending map[uint32]*requestState
	err     error
}

// Connect starts a single session. The host starts the daemon with serve --token TOKEN.
// A lost session invalidates all its open handles. Reconnect explicitly to start another.
func Connect(ctx context.Context, dial func(context.Context, string) (io.ReadWriteCloser, error)) (*Connection, error) {
	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	token := hex.EncodeToString(nonce[:])
	stream, err := dial(ctx, token)
	if err != nil {
		return nil, err
	}
	c := &Connection{stream: stream, done: make(chan struct{}), stopped: make(chan struct{}), pending: make(map[uint32]*requestState)}
	go func() {
		defer close(c.stopped)
		c.stop(c.read(token))
	}()
	startup, stop := context.WithTimeout(ctx, time.Minute)
	defer stop()
	hello, err := c.Request(startup, "hello", Object{"protocol": 1}, nil, nil)
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	if hello.Fields["protocol"] != float64(1) {
		_ = c.Close()
		return nil, errors.New("unsupported pi-env protocol")
	}
	c.info = hello.Fields
	go c.heartbeat()
	return c, nil
}

func (c *Connection) Info() Object          { return maps.Clone(c.info) }
func (c *Connection) Done() <-chan struct{} { return c.done }
func (c *Connection) stop(err error) {
	c.once.Do(func() { c.err = err; close(c.done); _ = c.stream.Close() })
}
func (c *Connection) Close() error {
	c.stop(io.ErrClosedPipe)
	<-c.stopped
	return nil
}

func (c *Connection) heartbeat() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-ticker.C:
			if err := c.write(ping, 0, Object{}, nil); err != nil {
				return
			}
		}
	}
}

func (c *Connection) read(token string) error {
	reader := bufio.NewReader(c.stream)
	marker := []byte("PI-ENV " + token + "\n")
	for {
		b, err := reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return err
		}
		if bytes.HasSuffix(b, marker) {
			break
		}
	}
	for {
		var header [13]byte
		if _, err := io.ReadFull(reader, header[:]); err != nil {
			return err
		}
		n := binary.BigEndian.Uint32(header[:4])
		meta := binary.BigEndian.Uint32(header[9:])
		if n < 9 || n > maxFrame || meta > n-9 {
			return errors.New("invalid pi-env frame length")
		}
		body := make([]byte, n-9)
		if _, err := io.ReadFull(reader, body); err != nil {
			return err
		}
		f := frame{kind: header[4], RequestID: binary.BigEndian.Uint32(header[5:9])}
		if f.kind == ping {
			continue
		}
		if f.kind != event && f.kind != result && f.kind != failure {
			return fmt.Errorf("unknown pi-env frame %d", f.kind)
		}
		if err := json.Unmarshal(body[:meta], &f.Fields); err != nil {
			return err
		}
		f.Payload = body[meta:]
		c.mu.Lock()
		state := c.pending[f.RequestID]
		c.mu.Unlock()
		if state != nil {
			select {
			case state.messages <- f:
			case <-state.done:
			case <-c.done:
				return io.ErrClosedPipe
			}
		}
	}
}

func (c *Connection) write(kind byte, id uint32, fields Object, payload []byte) error {
	raw, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if len(raw) > maxFrame-9 || len(payload) > maxFrame-9-len(raw) {
		return errors.New("pi-env frame exceeds 16 MiB")
	}
	var h [13]byte
	binary.BigEndian.PutUint32(h[:4], uint32(9+len(raw)+len(payload))) //nolint:gosec // The frame size was checked against 16 MiB.
	h[4] = kind
	binary.BigEndian.PutUint32(h[5:9], id)
	binary.BigEndian.PutUint32(h[9:], uint32(len(raw))) //nolint:gosec // Metadata fits in the same frame limit.
	c.writer.Lock()
	defer c.writer.Unlock()
	for _, part := range [][]byte{h[:], raw, payload} {
		if len(part) == 0 {
			continue
		}
		if _, err := c.stream.Write(part); err != nil {
			c.stop(err)
			return err
		}
	}
	return nil
}

// Request delivers events in order. The callback must return before it waits for another request.
func (c *Connection) Request(ctx context.Context, op string, fields Object, payload []byte, onEvent func(Reply)) (Reply, error) {
	if err := ctx.Err(); err != nil {
		return Reply{}, err
	}
	state := &requestState{messages: make(chan frame, 1), done: make(chan struct{})}
	c.mu.Lock()
	c.next++
	id := c.next
	c.pending[id] = state
	aborted := false
	c.mu.Unlock()
	defer func() {
		close(state.done)
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		// Release the reader first. A nested process stream may need it to acknowledge the cancel write.
		if aborted {
			_ = c.write(cancel, id, Object{}, nil)
		}
	}()
	args := Object{}
	maps.Copy(args, fields)
	args["op"] = op
	if err := c.write(request, id, args, payload); err != nil {
		return Reply{}, err
	}
	for {
		select {
		case <-ctx.Done():
			aborted = true
			return Reply{}, ctx.Err()
		case <-c.done:
			return Reply{}, c.err
		case f := <-state.messages:
			switch f.kind {
			case event:
				if onEvent != nil {
					onEvent(f.Reply)
				}
			case failure:
				code, _ := f.Fields["code"].(string)
				message, _ := f.Fields["message"].(string)
				path, _ := f.Fields["path"].(string)
				return f.Reply, &Error{Code: code, Message: message, Path: path}
			case result:
				return f.Reply, nil
			}
		}
	}
}

func (c *Connection) supports(feature string) bool {
	features, _ := c.info["features"].([]any)
	for _, f := range features {
		if f == feature {
			return true
		}
	}
	return false
}
