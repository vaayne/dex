package remote

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"

	"github.com/vaayne/dex/harness/env"
)

type ListingOptions struct {
	Hidden, Gitignore               *bool
	Exclude                         []string
	MaxEntries, MaxBytes, TimeoutMs *int
}
type Entry struct {
	Path string
	Kind string
}
type Listing struct {
	Entries   []Entry
	Truncated bool
}

// ListFiles uses the daemon's bounded walk and never follows child symlinks.
func (e *Environment) ListFiles(ctx context.Context, p string, o ListingOptions) (Listing, error) {
	if !e.conn.supports("listFiles") {
		return Listing{}, env.NewFileError(env.FileErrorNotSupported, "pi-env daemon does not support listing", p, nil)
	}
	fields := Object{"path": e.resolve(p), "exclude": o.Exclude}
	for key, n := range map[string]*int{"maxEntries": o.MaxEntries, "maxBytes": o.MaxBytes, "timeoutMs": o.TimeoutMs} {
		if n != nil {
			if *n < 0 {
				return Listing{}, errors.New("negative listing bound")
			}
			fields[key] = *n
		}
	}
	if o.Hidden != nil {
		fields["hidden"] = *o.Hidden
	}
	if o.Gitignore != nil {
		fields["gitignore"] = *o.Gitignore
	}
	r, err := e.conn.Request(ctx, "listFiles", fields, nil, nil)
	if err != nil {
		return Listing{}, fileError(p, err)
	}
	var l Listing
	l.Truncated, _ = r.Fields["truncated"].(bool)
	for b := r.Payload; len(b) > 0; {
		record, rest, ok := bytes.Cut(b, []byte{0})
		if !ok || len(record) < 2 {
			return Listing{}, errors.New("invalid file listing")
		}
		var kind string
		switch record[0] {
		case 'f':
			kind = "file"
		case 'd':
			kind = "directory"
		case 'l':
			kind = "symlink"
		default:
			return Listing{}, errors.New("unknown entry type")
		}
		l.Entries = append(l.Entries, Entry{Path: string(record[1:]), Kind: kind})
		b = rest
	}
	return l, nil
}

type SearchOptions struct {
	Gitignore      *bool
	Exclude, Defer []string
	MaxEntries     *int
}

type SearchResult struct {
	Matches []struct {
		Path  string
		Dir   bool
		Marks []int
	}
	Complete, Truncated bool
	Scanned             int
}
type Search struct{ h *handle }

func (e *Environment) OpenFileSearch(ctx context.Context, p string, o SearchOptions) (*Search, error) {
	if !e.conn.supports("search") {
		return nil, env.NewFileError(env.FileErrorNotSupported, "pi-env daemon does not support search", p, nil)
	}
	fields := Object{"exclude": o.Exclude, "defer": o.Defer}
	if o.Gitignore != nil {
		fields["gitignore"] = *o.Gitignore
	}
	if o.MaxEntries != nil {
		if *o.MaxEntries < 1 {
			return nil, errors.New("invalid search limit")
		}
		fields["maxEntries"] = *o.MaxEntries
	}
	h, err := e.open(ctx, "searchOpen", p, fields, nil)
	if err != nil {
		return nil, err
	}
	return &Search{h}, nil
}

func (s *Search) Query(ctx context.Context, q string, limit int) (SearchResult, error) {
	fields := Object{"query": q}
	if limit > 0 {
		fields["limit"] = min(limit, 200)
	}
	r, err := s.h.do(ctx, "searchQuery", fields, nil)
	if err != nil {
		return SearchResult{}, err
	}
	var v SearchResult
	b, err := json.Marshal(r.Fields)
	if err == nil {
		err = json.Unmarshal(b, &v, json.MatchCaseInsensitiveNames(true))
	}
	return v, err
}
func (s *Search) Close() error { return s.h.close() }

// Stream is one long-running daemon operation. Close cancels it and waits for callbacks to finish.
type Stream struct {
	Start Reply
	conn  *Connection
	stop  context.CancelFunc
	done  chan struct{}
	reply Reply
	err   error
}

func (s *Stream) Wait() (Reply, error)  { <-s.done; return s.reply, s.err }
func (s *Stream) Close() error          { s.stop(); <-s.done; return nil }
func (s *Stream) Done() <-chan struct{} { return s.done }

func (c *Connection) follow(ctx context.Context, op string, fields Object, callback func(Reply)) (*Stream, error) {
	ctx, stop := context.WithCancel(ctx)
	s := &Stream{conn: c, stop: stop, done: make(chan struct{})}
	ready := make(chan Reply, 1)
	go func() {
		defer close(s.done)
		defer stop()
		s.reply, s.err = c.Request(ctx, op, fields, nil, func(r Reply) {
			switch r.Fields["kind"] {
			case "started", "attached", "ready":
				ready <- r
			default:
				if callback != nil {
					callback(r)
				}
			}
		})
		close(ready)
	}()
	start, ok := <-ready
	if !ok {
		_, err := s.Wait()
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	s.Start = start
	return s, nil
}

type ProcessOptions struct {
	Cwd        string
	Argv       []string
	Env        map[string]string
	InheritEnv *bool
	OnOutput   func(Reply)
}

type Process struct {
	*Stream
	terminal bool
}

func (e *Environment) OpenProcess(ctx context.Context, o ProcessOptions) (*Process, error) {
	if !e.conn.supports("process") {
		return nil, env.NewFileError(env.FileErrorNotSupported, "pi-env daemon does not support processes", o.Cwd, nil)
	}
	return e.start(ctx, o, "process", Object{})
}
func (e *Environment) OpenTerminal(ctx context.Context, o ProcessOptions, cols, rows int) (*Process, error) {
	if cols < 1 || rows < 1 {
		return nil, errors.New("invalid terminal dimensions")
	}
	return e.start(ctx, o, "pty", Object{"cols": cols, "rows": rows})
}
func (e *Environment) start(ctx context.Context, o ProcessOptions, op string, fields Object) (*Process, error) {
	fields["cwd"] = e.resolve(o.Cwd)
	if len(o.Argv) > 0 {
		fields["argv"] = o.Argv
	}
	if o.Env != nil {
		fields["env"] = o.Env
	}
	if o.InheritEnv != nil {
		fields["inheritEnv"] = *o.InheritEnv
	}
	s, err := e.conn.follow(ctx, op, fields, o.OnOutput)
	if err != nil {
		return nil, err
	}
	return &Process{Stream: s, terminal: op == "pty"}, nil
}
func (p *Process) Write(ctx context.Context, data []byte) error {
	op := "processWrite"
	if p.terminal {
		op = "ptyWrite"
	}
	for len(data) > 0 {
		n := min(len(data), 1<<20)
		if _, err := p.conn.Request(ctx, op, Object{"target": p.Start.RequestID}, data[:n], nil); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}
func (p *Process) Resize(ctx context.Context, cols, rows int) error {
	if !p.terminal || cols < 1 || rows < 1 {
		return errors.New("invalid terminal resize")
	}
	_, err := p.conn.Request(ctx, "ptyResize", Object{"target": p.Start.RequestID, "cols": cols, "rows": rows}, nil, nil)
	return err
}
func (p *Process) CloseStdin(ctx context.Context) error {
	if p.terminal {
		return errors.New("terminal has no separate stdin")
	}
	_, err := p.conn.Request(ctx, "processCloseStdin", Object{"target": p.Start.RequestID}, nil, nil)
	return err
}

type WatchTarget struct {
	Path                      string
	Recursive, HiddenExcluded bool
	Exclude                   []string
}

func (e *Environment) Watch(ctx context.Context, targets []WatchTarget, onChange func(Reply)) (*Stream, error) {
	entries := make([]Object, 0, len(targets))
	for _, t := range targets {
		entries = append(entries, Object{"path": e.resolve(t.Path), "recursive": t.Recursive, "exclude": Object{"hidden": t.HiddenExcluded, "names": append([]string{}, t.Exclude...)}})
	}
	return e.conn.follow(ctx, "watch", Object{"targets": entries}, onChange)
}
