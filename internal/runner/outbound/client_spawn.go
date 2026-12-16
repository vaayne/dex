package outbound

import (
	"cmp"
	"context"
	"errors"
	"io"

	"github.com/sourcegraph/jsonrpc2"
)

// Process is one OAR CLI on a live Runner connection.
type Process struct {
	Pgid   int
	Stdout io.Reader

	ctx     context.Context
	cancel  context.CancelCauseFunc
	started chan int
	output  *byteQueue
	done    chan struct{}
	result  SpawnResult
	err     error
}

// Spawn starts the CLI and waits for the machine to report its process group.
func (c *Client) Spawn(ctx context.Context, params SpawnParams) (*Process, error) {
	select {
	case <-c.done:
		return nil, ErrOffline
	default:
	}
	if !c.Info().HasCapability(MethodSpawn) {
		return nil, errors.New("update dex-agent to use CLI")
	}
	callCtx, cancel := context.WithCancelCause(ctx)
	p := &Process{
		ctx: callCtx, cancel: cancel, started: make(chan int, 1),
		output: newByteQueue(), done: make(chan struct{}),
	}
	go func() {
		p.err = c.run(callCtx, MethodSpawn, &params, &p.result, nil, p)
		close(p.done)
		// The final reply follows all output. No handler can enqueue another chunk.
		close(p.started)
		close(p.output.chunks)
		cancel(nil)
	}()

	select {
	case group, ok := <-p.started:
		if !ok {
			return nil, cmp.Or(p.err, errors.New("runner did not confirm CLI process start"))
		}
		p.Pgid = group
	case <-c.done:
		cancel(ErrUnknown)
		return nil, ErrUnknown
	case <-ctx.Done():
		// The machine can have started the CLI. Wait until it confirms the cancel or the connection closes.
		<-p.done
		return nil, context.Cause(ctx)
	}
	p.Stdout = &processOutput{p: p}
	return p, nil
}

// Wait returns the final result.
func (p *Process) Wait() (SpawnResult, error) {
	<-p.done
	return p.result, p.err
}

// Kill asks the machine to stop the process. Wait confirms that the call ended.
func (p *Process) Kill() { p.cancel(nil) }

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
		case p.started <- packet.Pgid:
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
			if err := r.p.streamError(); err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		r.p.output.consume(data)
		r.pending = data
	}
}
