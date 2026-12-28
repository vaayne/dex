package remote

import (
	"context"
	"encoding/json/v2"
	"errors"
	"path"
	"sync"
	"time"

	"github.com/vaayne/dex/harness/env"
)

func metadata(p string, fields Object) (env.FileInfo, error) {
	kind, _ := fields["kind"].(string)
	size, _ := fields["size"].(float64)
	sec, _ := fields["mtimeSec"].(float64)
	nano, _ := fields["mtimeNsec"].(float64)
	if kind != "directory" && kind != "file" && kind != "symlink" {
		return env.FileInfo{}, env.NewFileError(env.FileErrorInvalid, "unsupported file kind", p, nil)
	}
	return env.FileInfo{Path: p, Name: path.Base(p), Size: int64(size), MtimeMs: sec*1000 + nano/1e6, Kind: env.FileKind(kind)}, nil
}
func (e *Environment) FileInfo(ctx context.Context, p string) (env.FileInfo, error) {
	p = e.resolve(p)
	fields, err := e.file(ctx, "lstat", p, nil)
	if err != nil {
		return env.FileInfo{}, err
	}
	return metadata(p, fields)
}

type handle struct {
	c     *Connection
	p     string
	id    float64
	close func() error
}

func (e *Environment) open(ctx context.Context, op, p string, fields Object, data []byte) (*handle, error) {
	p = e.resolve(p)
	fields["path"] = p
	r, err := e.conn.Request(ctx, op, fields, data, nil)
	if err != nil {
		return nil, fileError(p, err)
	}
	id, ok := r.Fields["handle"].(float64)
	if !ok {
		return nil, errors.New("missing remote handle")
	}
	h := &handle{c: e.conn, p: p, id: id}
	h.close = sync.OnceValue(func() error {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		_, err := h.do(cleanup, "close", Object{}, nil)
		return err
	})
	return h, nil
}
func (h *handle) do(ctx context.Context, op string, fields Object, data []byte) (Reply, error) {
	fields["handle"] = h.id
	r, err := h.c.Request(ctx, op, fields, data, nil)
	return r, fileError(h.p, err)
}
func (h *handle) Close(context.Context) error { return h.close() }

func (e *Environment) OpenBinaryReader(ctx context.Context, p string, o *env.OpenBinaryReaderOptions) (env.BinaryReader, error) {
	return e.open(ctx, "open", p, Object{"noFollow": o != nil && o.NoFollow}, nil)
}
func (h *handle) Info(ctx context.Context) (env.FileInfo, error) {
	r, err := h.do(ctx, "fstat", Object{}, nil)
	if err != nil {
		return env.FileInfo{}, err
	}
	return metadata(h.p, r.Fields)
}
func (h *handle) Read(ctx context.Context, offset, length int64) ([]byte, error) {
	if length < 0 || offset < 0 || length > 1<<53-1 || offset > 1<<53-1 {
		return nil, env.NewFileError(env.FileErrorInvalid, "invalid range", h.p, nil)
	}
	var out []byte
	for {
		n := min(length, 512<<10)
		r, err := h.do(ctx, "pread", Object{"offset": offset, "length": n}, nil)
		if err != nil {
			return nil, err
		}
		out = append(out, r.Payload...)
		if len(r.Payload) == 0 || int64(len(r.Payload)) >= length {
			return out, nil
		}
		offset += int64(len(r.Payload))
		length -= int64(len(r.Payload))
	}
}
func (h *handle) ScanLines(ctx context.Context, o env.ScanLinesOptions) (env.LineScan, error) {
	fields := Object{"startLine": o.StartLine}
	if o.EndLine != nil {
		fields["endLine"] = *o.EndLine
	}
	r, err := h.do(ctx, "scanLines", fields, nil)
	if err != nil {
		return env.LineScan{}, err
	}
	var result env.LineScan
	raw, err := json.Marshal(r.Fields)
	if err == nil {
		err = json.Unmarshal(raw, &result, json.MatchCaseInsensitiveNames(true))
	}
	return result, err
}

func (e *Environment) ReadBinaryFile(ctx context.Context, p string) ([]byte, error) {
	h, err := e.OpenBinaryReader(ctx, p, nil)
	if err != nil {
		return nil, err
	}
	defer h.Close(ctx)
	info, err := h.Info(ctx)
	if err != nil {
		return nil, err
	}
	if info.Size > 1<<31-1 {
		return nil, env.NewFileError(env.FileErrorInvalid, "file exceeds 2 GiB", p, nil)
	}
	return h.Read(ctx, 0, info.Size)
}
func (e *Environment) ReadTextFile(ctx context.Context, p string) (string, error) {
	raw, err := e.ReadBinaryFile(ctx, p)
	if err != nil {
		return "", err
	}
	d := env.NewStreamDecoder()
	return d.Decode(raw) + d.End(), nil
}

func (e *Environment) WriteFile(ctx context.Context, p string, v any) error {
	return e.write(ctx, p, v, false)
}
func (e *Environment) AppendFile(ctx context.Context, p string, v any) error {
	return e.write(ctx, p, v, true)
}
func (e *Environment) write(ctx context.Context, p string, v any, appendMode bool) error {
	var b []byte
	switch x := v.(type) {
	case []byte:
		b = x
	case string:
		b = []byte(x)
	default:
		return env.NewFileError(env.FileErrorInvalid, "expected string or bytes", p, nil)
	}
	const chunk = 512 << 10
	fields := Object{"path": e.resolve(p), "append": appendMode}
	if len(b) <= chunk {
		_, err := e.conn.Request(ctx, "write", fields, b, nil)
		return fileError(p, err)
	}
	stage := !appendMode && e.conn.supports("stagedWrite")
	if stage {
		fields["stage"] = true
		fields["size"] = len(b)
	} else {
		fields["keep"] = true
	}
	h, err := e.open(ctx, "write", p, fields, b[:chunk])
	if err != nil {
		return err
	}
	defer h.Close(ctx)
	for pos := chunk; pos < len(b); pos += chunk {
		op := "writeChunk"
		args := Object{}
		if stage {
			op = "stageChunk"
			args["offset"] = pos
		}
		if _, err := h.do(ctx, op, args, b[pos:min(pos+chunk, len(b))]); err != nil {
			return err
		}
	}
	if stage {
		_, err = h.do(ctx, "commit", Object{}, nil)
		return err
	}
	return h.Close(ctx)
}

func (e *Environment) OpenDirReader(ctx context.Context, p string) (env.DirReader, error) {
	return e.open(ctx, "opendir", p, Object{}, nil)
}
func (h *handle) Next(ctx context.Context, limit int) (env.DirPage, error) {
	if limit < 1 {
		return env.DirPage{}, env.NewFileError(env.FileErrorInvalid, "invalid page size", h.p, nil)
	}
	r, err := h.do(ctx, "readdir", Object{"max": limit}, nil)
	if err != nil {
		return env.DirPage{}, err
	}
	var page env.DirPage
	page.Done, _ = r.Fields["done"].(bool)
	entries, _ := r.Fields["entries"].([]any)
	for _, entry := range entries {
		obj, _ := entry.(Object)
		name, _ := obj["name"].(string)
		if fail, ok := obj["error"].(Object); ok {
			if fail["code"] == "ENOENT" {
				continue
			}
			code, _ := fail["code"].(string)
			msg, _ := fail["message"].(string)
			return env.DirPage{}, fileError(name, &Error{Code: code, Message: msg})
		}
		fields, _ := obj["info"].(Object)
		if fields["kind"] == "other" {
			continue
		}
		info, err := metadata(path.Join(h.p, name), fields)
		if err != nil {
			return env.DirPage{}, err
		}
		page.Entries = append(page.Entries, info)
	}
	return page, nil
}
func (e *Environment) ListDir(ctx context.Context, p string) ([]env.FileInfo, error) {
	h, err := e.OpenDirReader(ctx, p)
	if err != nil {
		return nil, err
	}
	defer h.Close(ctx)
	var entries []env.FileInfo
	for {
		page, err := h.Next(ctx, 1000)
		if err != nil {
			return nil, err
		}
		entries = append(entries, page.Entries...)
		if page.Done {
			return entries, nil
		}
	}
}
