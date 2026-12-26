package runner

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"path"
	"sync/atomic"
	"time"
	"unicode/utf8"
	"uuid"

	durableenv "github.com/Pi-in-Go/PiG/durable/env"
)

type beamExecEnv struct {
	// Reuse E2B path, cwd, command, and unsupported operation behavior.
	*e2bExecEnv
	handle *beamHandle
}

var _ durableenv.ExecutionEnv = (*beamExecEnv)(nil)

func beamFileError(target string, err error) error {
	if err == nil {
		return nil
	}
	code := durableenv.FileErrorUnknown
	if tool, ok := errors.AsType[beamToolError](err); ok {
		switch tool {
		case "ENOENT":
			code = durableenv.FileErrorNotFound
		case "EACCES", "EPERM":
			code = durableenv.FileErrorPermissionDenied
		case "ENOTDIR":
			code = durableenv.FileErrorNotDirectory
		case "EISDIR":
			code = durableenv.FileErrorIsDirectory
		case "ELOOP", "EXDEV", "EINVAL", "EFBIG", "ESTALE":
			code = durableenv.FileErrorInvalid
		}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		code = durableenv.FileErrorAborted
	}
	return durableenv.NewFileError(code, err.Error(), target, err)
}

func (e *beamExecEnv) filesystem(ctx context.Context, op, target string, args map[string]any, value any) error {
	return beamFileError(target, e.handle.operate(ctx, func(active context.Context) error {
		args["path"] = target
		return e.handle.client.tool(active, e.handle.id, op, args, value)
	}))
}

func (e *beamExecEnv) CanonicalPath(ctx context.Context, target string) (string, error) {
	var result struct {
		Path string `json:"path"`
	}
	err := e.filesystem(ctx, "canonical", e.resolve(target), map[string]any{}, &result)
	return result.Path, err
}

type beamFileInfo struct {
	Name     string              `json:"name"`
	Kind     durableenv.FileKind `json:"kind"`
	Size     int64               `json:"size"`
	MtimeMs  float64             `json:"mtimeMs"`
	Identity string              `json:"identity"`
}

func (i beamFileInfo) info(name string) durableenv.FileInfo {
	return durableenv.FileInfo{Path: name, Name: path.Base(name), Kind: i.Kind, Size: i.Size, MtimeMs: i.MtimeMs}
}

func (e *beamExecEnv) FileInfo(ctx context.Context, target string) (durableenv.FileInfo, error) {
	target = e.resolve(target)
	var info beamFileInfo
	err := e.filesystem(ctx, "stat", target, map[string]any{}, &info)
	return info.info(target), err
}

func (e *beamExecEnv) Exists(ctx context.Context, target string) (bool, error) {
	_, err := e.FileInfo(ctx, target)
	var fileErr *durableenv.FileError
	if errors.As(err, &fileErr) && fileErr.Code == durableenv.FileErrorNotFound {
		return false, nil
	}
	return err == nil, err
}

func (e *beamExecEnv) ListDir(ctx context.Context, target string) ([]durableenv.FileInfo, error) {
	target = e.resolve(target)
	var result struct {
		Entries []beamFileInfo `json:"entries"`
	}
	if err := e.filesystem(ctx, "list", target, map[string]any{}, &result); err != nil {
		return nil, err
	}
	out := make([]durableenv.FileInfo, 0, len(result.Entries))
	for _, entry := range result.Entries {
		out = append(out, entry.info(path.Join(target, entry.Name)))
	}
	return out, nil
}

func (e *beamExecEnv) OpenDirReader(ctx context.Context, target string) (durableenv.DirReader, error) {
	entries, err := e.ListDir(ctx, target)
	if err != nil {
		return nil, err
	}
	return &sliceDirReader{entries: entries}, nil
}

func (e *beamExecEnv) CreateDir(ctx context.Context, target string, opts *durableenv.CreateDirOptions) error {
	recursive := opts == nil || opts.Recursive == nil || *opts.Recursive
	return e.filesystem(ctx, "mkdir", e.resolve(target), map[string]any{"recursive": recursive}, nil)
}

func (e *beamExecEnv) Remove(ctx context.Context, target string, opts *durableenv.RemoveOptions) error {
	err := e.filesystem(ctx, "remove", e.resolve(target), map[string]any{"recursive": opts != nil && opts.Recursive}, nil)
	var fileErr *durableenv.FileError
	if opts != nil && opts.Force && errors.As(err, &fileErr) && fileErr.Code == durableenv.FileErrorNotFound {
		return nil
	}
	return err
}

func (e *beamExecEnv) WriteFile(ctx context.Context, target string, content any) error {
	target = e.resolve(target)
	var data []byte
	switch v := content.(type) {
	case string:
		data = []byte(v)
	case []byte:
		data = v
	default:
		return durableenv.NewFileError(durableenv.FileErrorInvalid, "invalid file content", target, nil)
	}
	return beamFileError(target, e.handle.operate(ctx, func(active context.Context) error {
		return e.handle.writeFile(active, target, data)
	}))
}

func (h *beamHandle) writeFile(ctx context.Context, target string, data []byte) (err error) {
	temp := path.Join(path.Dir(target), ".dex-beam-"+uuid.NewV7().String())
	args := map[string]any{"temp": temp}
	defer func() {
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			err = errors.Join(err, h.client.tool(cleanup, h.id, "write-abort", args, nil))
		}
	}()
	if err := h.client.tool(ctx, h.id, "write-start", args, nil); err != nil {
		return err
	}
	for offset := 0; offset < len(data); {
		end := min(offset+beamChunk, len(data))
		env := map[string]string{"DEX_BEAM_FILE_DATA": base64.StdEncoding.EncodeToString(data[offset:end])}
		if err := h.client.toolWithEnv(ctx, h.id, "write-chunk", map[string]any{
			"temp": temp, "offset": offset,
		}, env, nil); err != nil {
			return err
		}
		offset = end
	}
	return h.client.tool(ctx, h.id, "write-commit", map[string]any{
		"temp": temp, "path": target, "size": len(data),
	}, nil)
}

type beamReader struct {
	h        *beamHandle
	target   string
	root     string
	noFollow bool
	maxBytes int64
	info     beamFileInfo
	closed   atomic.Bool
}

func (r *beamReader) Info(ctx context.Context) (durableenv.FileInfo, error) {
	if err := r.check(ctx); err != nil {
		return durableenv.FileInfo{}, err
	}
	return r.info.info(r.target), nil
}

func (r *beamReader) check(ctx context.Context) error {
	if r.closed.Load() {
		return durableenv.NewFileError(durableenv.FileErrorInvalid, "Binary reader is closed", r.target, nil)
	}
	return checkE2BAborted(ctx, r.target)
}

func (r *beamReader) part(ctx context.Context, offset, size int64) ([]byte, beamFileInfo, error) {
	var reply struct {
		Info  beamFileInfo `json:"info"`
		Frame beamFrame    `json:"frame"`
	}
	args := map[string]any{
		"path": r.target, "root": r.root, "noFollow": r.noFollow, "offset": offset, "length": size, "maxBytes": r.maxBytes,
	}
	if r.info.Identity != "" {
		args["identity"] = r.info.Identity
	}
	if err := r.h.client.tool(ctx, r.h.id, "read", args, &reply); err != nil {
		return nil, beamFileInfo{}, err
	}
	if reply.Info.Kind != durableenv.FileKindFile || reply.Info.Identity == "" || reply.Info.Size < 0 || reply.Info.Size > r.maxBytes {
		return nil, beamFileInfo{}, errors.New("invalid Beam file metadata")
	}
	want := min(size, max(0, reply.Info.Size-offset))
	if reply.Frame.Length == nil || *reply.Frame.Length != want {
		return nil, beamFileInfo{}, errors.New("file changed in Beam or the read was incomplete")
	}
	raw, err := reply.Frame.decode(offset, size)
	return raw, reply.Info, err
}

func (r *beamReader) Read(ctx context.Context, offset, length int64) ([]byte, error) {
	if err := r.check(ctx); err != nil {
		return nil, err
	}
	if offset < 0 || length < 0 || length > math.MaxInt64-offset {
		return nil, durableenv.NewFileError(durableenv.FileErrorInvalid, "Invalid range", r.target, nil)
	}
	var data []byte
	err := r.h.operate(ctx, func(active context.Context) error {
		return r.read(active, offset, length, func(raw []byte) { data = append(data, raw...) })
	})
	if err != nil {
		return nil, beamFileError(r.target, err)
	}
	return data, nil
}

func (r *beamReader) read(ctx context.Context, offset, length int64, consume func([]byte)) error {
	end := min(r.info.Size, offset+length)
	for offset < end {
		size := min(end-offset, beamChunk)
		raw, _, err := r.part(ctx, offset, size)
		if err != nil {
			return err
		}
		if int64(len(raw)) != size {
			return errors.New("file changed in Beam during reading")
		}
		consume(raw)
		offset += size
	}
	return nil
}

func (r *beamReader) ScanLines(ctx context.Context, opts durableenv.ScanLinesOptions) (durableenv.LineScan, error) {
	if err := r.check(ctx); err != nil {
		return durableenv.LineScan{}, err
	}
	scanner, err := durableenv.NewLineScanner(opts.StartLine, opts.EndLine)
	if err != nil {
		return durableenv.LineScan{}, beamFileError(r.target, err)
	}
	err = r.h.operate(ctx, func(active context.Context) error {
		return r.read(active, 0, r.info.Size, func(chunk []byte) { scanner.Push(chunk) })
	})
	if err != nil {
		return durableenv.LineScan{}, beamFileError(r.target, err)
	}
	return scanner.Finish(), nil
}

func (r *beamReader) Close(context.Context) error {
	r.closed.Store(true)
	return nil
}

func (e *beamExecEnv) OpenBinaryReader(ctx context.Context, target string, opts *durableenv.OpenBinaryReaderOptions) (durableenv.BinaryReader, error) {
	r := &beamReader{h: e.handle, target: e.resolve(target), noFollow: opts != nil && opts.NoFollow, maxBytes: math.MaxInt64}
	err := e.handle.operate(ctx, func(active context.Context) error {
		_, info, err := r.part(active, 0, 0)
		r.info = info
		return err
	})
	if err != nil {
		return nil, beamFileError(r.target, err)
	}
	return r, nil
}

func (e *beamExecEnv) ReadBinaryFile(ctx context.Context, target string) ([]byte, error) {
	reader, err := e.OpenBinaryReader(ctx, target, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close(context.WithoutCancel(ctx)) }()
	info, err := reader.Info(ctx)
	if err != nil {
		return nil, err
	}
	return reader.Read(ctx, 0, info.Size)
}

func (e *beamExecEnv) ReadTextFile(ctx context.Context, target string) (string, error) {
	data, err := e.ReadBinaryFile(ctx, target)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(data) {
		return "", durableenv.NewFileError(durableenv.FileErrorInvalid, "File is not UTF-8", target, nil)
	}
	return string(data), nil
}

func (e *beamExecEnv) readFileIn(ctx context.Context, root, relative string, maxBytes int64) ([]byte, error) {
	if root == "" || maxBytes < 0 {
		return nil, errors.New("workspace and a non-negative file limit are required")
	}
	clean, err := validateRelativePath(relative)
	if err != nil {
		return nil, err
	}
	root = e.resolve(root)
	r := &beamReader{h: e.handle, target: path.Join(root, clean), root: root, noFollow: true, maxBytes: maxBytes}
	var data []byte
	err = e.handle.operate(ctx, func(active context.Context) error {
		_, info, err := r.part(active, 0, 0)
		if err != nil {
			return fmt.Errorf("deliver a regular file within the workspace of at most %d bytes: %w", maxBytes, err)
		}
		r.info = info
		return r.read(active, 0, info.Size, func(raw []byte) { data = append(data, raw...) })
	})
	if err != nil {
		return nil, beamFileError(r.target, err)
	}
	return data, nil
}
