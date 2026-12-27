package codemode

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"time"
)

// Remote connects to one trusted sandbox worker per script. The host owns authentication.
// Only declarations, script state and call outcomes cross the connection.
type Remote struct {
	Fingerprint string
	Dial        func(context.Context) (io.ReadWriteCloser, error)
}

type startRequest struct {
	Code        string
	Options     RunOptions
	Fingerprint string
}

type delivery struct {
	ID      int
	At      int64
	Outcome Outcome
}

type step struct {
	Calls  []Call
	Result *Result
	Error  string
}

type exchange struct {
	encoder *jsontext.Encoder
	decoder *jsontext.Decoder
}

func channel(stream io.ReadWriter) *exchange {
	return &exchange{encoder: jsontext.NewEncoder(stream), decoder: jsontext.NewDecoder(stream)}
}

func (r *Run) exchange(message any) error {
	if err := json.MarshalEncode(r.peer.encoder, message); err != nil {
		return err
	}
	var update step
	if err := json.UnmarshalDecode(r.peer.decoder, &update); err != nil {
		return err
	}
	if update.Error != "" {
		return errors.New(update.Error)
	}
	for _, call := range update.Calls {
		if call.ID != len(r.calls)+1 {
			return errors.New("invalid remote call sequence")
		}
		r.calls = append(r.calls, call)
		r.pending[call.ID] = true
	}
	if update.Result != nil {
		r.done = true
		r.result = *update.Result
	} else if len(r.pending) == 0 {
		return errors.New("remote execution stalled")
	}
	return nil
}

func (s *Sandbox) startRemote(ctx context.Context, code string, opts RunOptions, stop func()) (*Run, error) {
	stream, err := s.options.Remote.Dial(ctx)
	if err != nil {
		stop()
		return nil, err
	}
	closeStream := context.AfterFunc(ctx, func() { _ = stream.Close() })
	r := &Run{ctx: ctx, pending: map[int]bool{}, peer: channel(stream), stop: func() {
		if closeStream() {
			_ = stream.Close()
		}
		stop()
	}}
	r.remoteStep(startRequest{Code: code, Options: opts, Fingerprint: s.options.Remote.Fingerprint})
	return r, nil
}
func (r *Run) remoteStep(message any) {
	err := r.exchange(message)
	if err != nil && r.ctx.Err() != nil {
		err = r.ctx.Err()
	}
	r.fail(err)
}

// ServeRemote runs one script. The server enforces its own heap and time limits.
// The connection must unblock reads and writes when closed.
func (s *Sandbox) ServeRemote(ctx context.Context, stream io.ReadWriteCloser) error {
	defer stream.Close()
	if s.options.Remote != nil {
		return errors.New("expected a local sandbox")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cmpTimeout(s.options.TimeoutMs)*float64(time.Millisecond)))
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = stream.Close() })
	defer stop()
	peer := channel(stream)
	var start startRequest
	if err := json.UnmarshalDecode(peer.decoder, &start); err != nil {
		return err
	}
	if start.Fingerprint != s.Fingerprint() {
		return json.MarshalEncode(peer.encoder, step{Error: "remote sandbox fingerprint changed"})
	}
	run, err := s.Start(ctx, start.Code, start.Options)
	if err != nil {
		return json.MarshalEncode(peer.encoder, step{Error: err.Error()})
	}
	defer run.Close()
	sent := 0
	for {
		update := step{Calls: run.Calls()[sent:]}
		sent += len(update.Calls)
		result, done := run.Result()
		if done {
			update.Result = &result
		}
		if err := json.MarshalEncode(peer.encoder, update); err != nil || done {
			return err
		}
		var next delivery
		if err := json.UnmarshalDecode(peer.decoder, &next); err != nil {
			return err
		}
		if err := run.Deliver(next.ID, next.At, next.Outcome); err != nil {
			return err
		}
	}
}
