package outbound

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"

	"github.com/sourcegraph/jsonrpc2"
)

// Process is one ACP CLI on a live Runner connection.
type Process struct {
	Pgid   int
	Stdin  io.WriteCloser
	Stdout io.Reader

	client  *Client
	ctx     context.Context
	cancel  context.CancelCauseFunc
	started chan SpawnedParams
	output  *byteQueue
	done    chan struct{}
	result  SpawnResult
	err     error
}

// Spawn starts the CLI and waits for the machine to accept its stdin.
func (c *Client) Spawn(ctx context.Context, params SpawnParams) (*Process, error) {
	select {
	case <-c.done:
		return nil, ErrOffline
	default:
	}
	callCtx, cancel := context.WithCancelCause(ctx)
	p := &Process{
		client: c, ctx: callCtx, cancel: cancel, started: make(chan SpawnedParams, 1),
		output: newByteQueue(), done: make(chan struct{}),
	}
	go func() {
		p.err = c.run(callCtx, MethodSpawn, &params, &p.result, nil, p)
		close(p.output.chunks)
		close(p.done)
		cancel(nil)
	}()

	var started SpawnedParams
	select {
	case started = <-p.started:
	case <-p.done:
		select {
		case started = <-p.started:
		default:
			if p.err != nil {
				return nil, p.err
			}
			return nil, errors.New("runner did not confirm ACP process start")
		}
	case <-c.done:
		cancel(ErrUnknown)
		return nil, ErrUnknown
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	input := &processInput{p: p, id: started.Identity, writes: make(chan inputWrite)}
	p.Pgid, p.Stdin, p.Stdout = started.Pgid, input, &processOutput{p: p}
	go input.run()
	return p, nil
}

// Wait returns the final result without waiting for a reader to consume stdout.
func (p *Process) Wait() (SpawnResult, error) {
	<-p.done
	return p.result, p.err
}

// Kill asks the machine to stop the process. Wait confirms that the call ended.
func (p *Process) Kill() { p.cancel(nil) }

func (p *Process) streamError() error {
	select {
	case <-p.done:
		return p.err
	default:
	}
	cause := context.Cause(p.ctx)
	select {
	case <-p.done:
		return p.err
	default:
		return cause
	}
}

func (c *Client) handleProcess(req *jsonrpc2.Request) {
	if !req.Notif {
		return
	}
	var packet struct {
		Identity
		Pgid int    `json:"pgid"`
		Data []byte `json:"data"`
	}
	err := decode(req.Params, &packet)
	if err != nil && decode(req.Params, &packet.Identity) != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	call := c.calls[packet.Tag]
	if call == nil || call.process == nil || call.ctx.Err() != nil {
		return
	}
	p := call.process
	if err != nil {
		p.cancel(err)
		return
	}
	switch req.Method {
	case MethodSpawned:
		if packet.Pgid <= 0 {
			p.cancel(errors.New("runner reported an invalid process group"))
			return
		}
		select {
		case p.started <- SpawnedParams{Identity: packet.Identity, Pgid: packet.Pgid}:
		default:
		}
	case MethodStdout:
		if len(packet.Data) == 0 || len(packet.Data) > maxSpawnChunk {
			p.cancel(errors.New("invalid runner output chunk"))
			return
		}
		if !p.output.push(packet.Data) {
			p.cancel(errOutputBackpressure)
		}
	}
}

type processOutput struct {
	p       *Process
	pending []byte
}

func (r *processOutput) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	for {
		if err := r.p.streamError(); err != nil {
			return 0, err
		}
		if len(r.pending) != 0 {
			n := copy(b, r.pending)
			r.pending = r.pending[n:]
			return n, nil
		}
		var data []byte
		var ok bool
		select {
		case <-r.p.done:
			data, ok = <-r.p.output.chunks
		default:
			select {
			case data, ok = <-r.p.output.chunks:
			case <-r.p.ctx.Done():
				continue
			}
		}
		if !ok {
			if _, err := r.p.Wait(); err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		r.p.output.consume(data)
		r.pending = data
	}
}

type processInput struct {
	p      *Process
	id     Identity
	writes chan inputWrite
	mu     sync.Mutex
	closed bool
}

type inputWrite struct {
	params InputParams
	done   chan error
}

func (w *processInput) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, io.ErrClosedPipe
	}
	var written int
	for len(data) > 0 {
		n := min(len(data), maxSpawnChunk)
		if err := w.send(InputParams{Identity: w.id, Data: bytes.Clone(data[:n])}); err != nil {
			return written, err
		}
		written += n
		data = data[n:]
	}
	return written, nil
}

func (w *processInput) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	return w.send(InputParams{Identity: w.id, EOF: true})
}

func (w *processInput) endError() error {
	if err := w.p.streamError(); err != nil {
		return err
	}
	return io.ErrClosedPipe
}

// JSON-RPC writes can wait on the session send lock. Keep one write off the
// caller's goroutine so cancel and disconnect can release the caller at once.
func (w *processInput) send(params InputParams) error {
	write := inputWrite{params: params, done: make(chan error, 1)}
	select {
	case w.writes <- write:
	case <-w.p.done:
		return w.endError()
	case <-w.p.ctx.Done():
		return w.endError()
	}
	select {
	case err := <-write.done:
		return err
	case <-w.p.done:
		return w.endError()
	case <-w.p.ctx.Done():
		return w.endError()
	}
}

func (w *processInput) run() {
	for {
		select {
		case write := <-w.writes:
			if w.p.ctx.Err() != nil {
				return
			}
			err := w.p.client.conn.Notify(w.p.ctx, MethodInput, write.params)
			if err != nil {
				err = errors.Join(ErrUnknown, err)
				w.p.cancel(err)
				w.p.client.Close()
			}
			write.done <- err
			if err != nil || write.params.EOF {
				return
			}
		case <-w.p.ctx.Done():
			return
		}
	}
}
