package remote

import (
	"context"
	"errors"
)

func (p *Process) Foreground(ctx context.Context) (Object, error) {
	if !p.terminal {
		return nil, errors.New("expected a terminal")
	}
	r, err := p.conn.Request(ctx, "ptyForeground", Object{"target": p.Start.RequestID}, nil, nil)
	return r.Fields, err
}

func (c *Connection) checkKeep(scope string) error {
	if scope == "" {
		return errors.New("empty terminal scope")
	}
	if !c.supports("keptPty") {
		return &Error{Code: "not_supported", Message: "daemon cannot keep terminals"}
	}
	return nil
}

// OpenKeptTerminal returns an attachment. Closing the attachment leaves the
// program running. Use CloseTerminal with Start.Fields["kept"] to destroy it.
func (e *Environment) OpenKeptTerminal(ctx context.Context, o ProcessOptions, cols, rows int, scope, tag string) (*Process, error) {
	if err := e.conn.checkKeep(scope); err != nil {
		return nil, err
	}
	if cols < 1 || rows < 1 {
		return nil, errors.New("invalid terminal dimensions")
	}
	return e.start(ctx, o, "pty", Object{"cols": cols, "rows": rows, "keep": Object{"scope": scope, "tag": tag}})
}

func (c *Connection) AttachTerminal(ctx context.Context, scope, id string, from int64, output func(Reply)) (*Process, error) {
	if err := c.checkKeep(scope); err != nil {
		return nil, err
	}
	s, err := c.follow(ctx, "ptyAttach", Object{"scope": scope, "id": id, "from": from}, output)
	if err != nil {
		return nil, err
	}
	return &Process{Stream: s, terminal: true}, nil
}

func (c *Connection) ListTerminals(ctx context.Context, scope string) ([]Object, error) {
	if err := c.checkKeep(scope); err != nil {
		return nil, err
	}
	r, err := c.Request(ctx, "ptyList", Object{"scope": scope}, nil, nil)
	if err != nil {
		return nil, err
	}
	items, ok := r.Fields["terminals"].([]any)
	if !ok {
		return nil, errors.New("invalid terminal list")
	}
	terminals := make([]Object, len(items))
	for i, value := range items {
		item, ok := value.(Object)
		if !ok {
			return nil, errors.New("invalid terminal")
		}
		terminals[i] = item
	}
	return terminals, nil
}

func (c *Connection) CloseTerminal(ctx context.Context, scope, id string) error {
	if err := c.checkKeep(scope); err != nil {
		return err
	}
	_, err := c.Request(ctx, "ptyClose", Object{"scope": scope, "id": id}, nil, nil)
	return err
}
