package outbound

import (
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

	client      *Client
	ctx         context.Context
	cancel      context.CancelCauseFunc
	started     chan SpawnedParams
	output      *byteQueue
	outputEnded bool
	done        chan struct{}
	result      SpawnResult
	err         error
}

// Spawn starts the CLI and waits for the machine to accept its stdin.
func (c *Client) Spawn(ctx context.Context, params SpawnParams) (*Process, error) {
	select {
	case <-c.done:
		return nil, ErrOffline
	default:
	}
	if !c.Info().HasCapability(CapabilitySpawnTerm) {
		params.GracefulTerm, params.CaptureStderr = false, false
	}
	callCtx, cancel := context.WithCancelCause(ctx)
	p := &Process{
		client: c, ctx: callCtx, cancel: cancel, started: make(chan SpawnedParams, 1),
		output: newByteQueue(), done: make(chan struct{}),
	}
	go func() {
		p.err = c.run(callCtx, MethodSpawn, &params, &p.result, nil, p)
		close(p.done)
		// run has removed the call. The socket handler can no longer close stdout.
		p.endOutput()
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
		// The machine can have started the CLI. Wait until it confirms the cancel or the connection closes.
		<-p.done
		return nil, context.Cause(ctx)
	}
	p.Pgid = started.Pgid
	p.Stdin = &processInput{p: p, id: started.Identity}
	p.Stdout = &processOutput{p: p}
	return p, nil
}

// Wait returns the final result. For a normal stop, close stdin or read stdout to EOF.
func (p *Process) Wait() (SpawnResult, error) {
	<-p.done
	return p.result, p.err
}

// Kill asks the machine to stop the process. Wait confirms that the call ended.
func (p *Process) Kill() { p.cancel(nil) }

func (p *Process) endOutput() {
	if !p.outputEnded {
		p.outputEnded = true
		close(p.output.chunks)
	}
}

func (p *Process) streamError() error {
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
		if p.outputEnded {
			return
		}
		if len(packet.Data) == 0 {
			p.endOutput()
			return
		}
		if len(packet.Data) > maxSpawnChunk {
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
			if err := r.p.streamError(); err != nil {
				return 0, err
			}
			if err := r.p.Stdin.Close(); err != nil && !errors.Is(err, io.ErrClosedPipe) {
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
	mu     sync.Mutex
	closed bool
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
		if err := w.send(InputParams{Identity: w.id, Data: data[:n]}); err != nil {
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

func (w *processInput) send(params InputParams) error {
	if err := w.p.streamError(); err != nil {
		return err
	}
	select {
	case <-w.p.done:
		return io.ErrClosedPipe
	default:
	}
	if err := w.p.client.conn.Notify(w.p.ctx, MethodInput, params); err != nil {
		w.p.client.Close()
		return errors.Join(ErrUnknown, err)
	}
	return nil
}
