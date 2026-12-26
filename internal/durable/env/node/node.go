// Package node implements the local execution environment from pi-durable.
package node

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"uuid"

	"github.com/vaayne/dex/internal/durable/env"
)

type ExecutionEnvOptions struct {
	Cwd, ShellPath string
	ShellEnv       map[string]string
	Watch          WatchOptions
}
type ExecutionEnv struct {
	mu       sync.RWMutex
	cwd      string
	opts     ExecutionEnvOptions
	children map[*os.Process]struct{}
}

func NewNodeExecutionEnv(opts ExecutionEnvOptions) *ExecutionEnv {
	return &ExecutionEnv{cwd: opts.Cwd, opts: opts, children: make(map[*os.Process]struct{})}
}

var _ env.ExecutionEnv = (*ExecutionEnv)(nil)

func (*ExecutionEnv) ID() string          { return "node:local" }
func (e *ExecutionEnv) Cwd() string       { e.mu.RLock(); defer e.mu.RUnlock(); return e.cwd }
func (e *ExecutionEnv) SetCwd(cwd string) { e.mu.Lock(); defer e.mu.Unlock(); e.cwd = cwd }
func (e *ExecutionEnv) resolve(p string) string {
	switch {
	case p == "~":
		p, _ = os.UserHomeDir()
	case strings.HasPrefix(p, "~/") || runtime.GOOS == "windows" && strings.HasPrefix(p, `~\`):
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, p[2:])
	case strings.HasPrefix(p, "file://"):
		if u, err := url.Parse(p); err == nil && (u.Host == "" || u.Host == "localhost") {
			if runtime.GOOS == "windows" {
				p = filepath.FromSlash(strings.TrimPrefix(u.Path, "/"))
			} else {
				p = u.Path
			}
		}
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(e.Cwd(), p)
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}
func (e *ExecutionEnv) AbsolutePath(_ context.Context, p string) (string, error) {
	return e.resolve(p), nil
}
func (*ExecutionEnv) JoinPath(_ context.Context, parts []string) (string, error) {
	if joined := filepath.Join(parts...); joined != "" {
		return joined, nil
	}
	return ".", nil
}

func fileError(p string, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*env.FileError](err); ok {
		return err
	}
	code := env.FileErrorUnknown
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		code = env.FileErrorAborted
	case errors.Is(err, os.ErrNotExist):
		code = env.FileErrorNotFound
	case errors.Is(err, os.ErrPermission):
		code = env.FileErrorPermissionDenied
	case errors.Is(err, syscall.ENOTDIR):
		code = env.FileErrorNotDirectory
	case errors.Is(err, syscall.EISDIR):
		code = env.FileErrorIsDirectory
	case errors.Is(err, os.ErrInvalid), errors.Is(err, os.ErrClosed), errors.Is(err, syscall.ENAMETOOLONG), errors.Is(err, syscall.EEXIST), errors.Is(err, syscall.ELOOP):
		code = env.FileErrorInvalid
	}
	return env.NewFileError(code, err.Error(), p, err)
}
func fileOp[T any](ctx context.Context, p string, op func() (T, error)) (T, error) {
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, fileError(p, err)
	}
	value, err := op()
	return value, fileError(p, err)
}
func fileAction(ctx context.Context, p string, op func() error) error {
	_, err := fileOp(ctx, p, func() (struct{}, error) { return struct{}{}, op() })
	return err
}
func (e *ExecutionEnv) ReadBinaryFile(ctx context.Context, p string) ([]byte, error) {
	p = e.resolve(p)
	return fileOp(ctx, p, func() ([]byte, error) { return os.ReadFile(p) }) //nolint:gosec // execution env reads tool-requested paths
}
func (e *ExecutionEnv) ReadTextFile(ctx context.Context, p string) (string, error) {
	data, err := e.ReadBinaryFile(ctx, p)
	if err != nil {
		return "", err
	}
	var decoder env.RangeDecoder
	return decoder.Decode(data) + decoder.Flush(), nil
}
func (e *ExecutionEnv) write(ctx context.Context, p string, data any, flag int) error {
	p = e.resolve(p)
	return fileAction(ctx, p, func() error {
		var raw []byte
		switch v := data.(type) {
		case []byte:
			raw = v
		case string:
			raw = []byte(v)
		default:
			return env.NewFileError(env.FileErrorInvalid, fmt.Sprintf("expected string or bytes, got %T", data), p, nil)
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|flag, 0o600) //nolint:gosec // execution env writes tool-requested paths
		if err != nil {
			return err
		}
		_, err = f.Write(raw)
		return errors.Join(err, f.Close())
	})
}
func (e *ExecutionEnv) WriteFile(ctx context.Context, p string, data any) error {
	return e.write(ctx, p, data, os.O_TRUNC)
}
func (e *ExecutionEnv) AppendFile(ctx context.Context, p string, data any) error {
	return e.write(ctx, p, data, os.O_APPEND)
}
func (e *ExecutionEnv) TruncateFile(ctx context.Context, p string, size int64) error {
	p = e.resolve(p)
	return fileAction(ctx, p, func() error {
		if size < 0 || size > 1<<53-1 {
			return os.ErrInvalid
		}
		return os.Truncate(p, size)
	})
}
func (e *ExecutionEnv) FlushFile(ctx context.Context, p string) error {
	p = e.resolve(p)
	return fileAction(ctx, p, func() error {
		f, err := os.OpenFile(p, os.O_RDWR, 0) //nolint:gosec // execution env flushes tool-requested file
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if info.IsDir() {
			return syscall.EISDIR
		}
		return f.Sync()
	})
}
func (e *ExecutionEnv) FlushDir(ctx context.Context, p string) error {
	p = e.resolve(p)
	return fileAction(ctx, p, func() error {
		f, err := openDirectory(p, true)
		if err != nil {
			return err
		}
		defer f.Close()
		return f.Sync()
	})
}
func (e *ExecutionEnv) RenameFile(ctx context.Context, from, to string) error {
	from, to = e.resolve(from), e.resolve(to)
	return fileAction(ctx, to, func() error { return os.Rename(from, to) })
}
func toInfo(p string, f os.FileInfo) (env.FileInfo, error) {
	var kind env.FileKind
	switch {
	case f.Mode().IsRegular():
		kind = env.FileKindFile
	case f.IsDir():
		kind = env.FileKindDirectory
	case f.Mode()&os.ModeSymlink != 0:
		kind = env.FileKindSymlink
	default:
		return env.FileInfo{}, env.NewFileError(env.FileErrorInvalid, "Unsupported file kind", p, nil)
	}
	return env.FileInfo{Name: filepath.Base(p), Path: p, Kind: kind, Size: f.Size(), MtimeMs: float64(f.ModTime().UnixNano()) / 1e6}, nil
}
func (e *ExecutionEnv) FileInfo(ctx context.Context, p string) (env.FileInfo, error) {
	p = e.resolve(p)
	return fileOp(ctx, p, func() (env.FileInfo, error) {
		info, err := os.Lstat(p)
		if err != nil {
			return env.FileInfo{}, err
		}
		return toInfo(p, info)
	})
}
func (e *ExecutionEnv) ListDir(ctx context.Context, p string) ([]env.FileInfo, error) {
	p = e.resolve(p)
	return fileOp(ctx, p, func() ([]env.FileInfo, error) {
		entries, err := os.ReadDir(p)
		if err != nil {
			return nil, err
		}
		result := make([]env.FileInfo, 0, len(entries))
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			child := filepath.Join(p, entry.Name())
			info, err := entry.Info()
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, fileError(child, err)
			}
			if value, err := toInfo(child, info); err == nil {
				result = append(result, value)
			}
		}
		return result, nil
	})
}
func (e *ExecutionEnv) CanonicalPath(ctx context.Context, p string) (string, error) {
	p = e.resolve(p)
	return fileOp(ctx, p, func() (string, error) { return filepath.EvalSymlinks(p) })
}
func (e *ExecutionEnv) Exists(ctx context.Context, p string) (bool, error) {
	_, err := e.FileInfo(ctx, p)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
func (e *ExecutionEnv) CreateDir(ctx context.Context, p string, o *env.CreateDirOptions) error {
	p = e.resolve(p)
	return fileAction(ctx, p, func() error {
		if o != nil && o.Recursive != nil && !*o.Recursive {
			return os.Mkdir(p, 0o750)
		}
		return os.MkdirAll(p, 0o750)
	})
}
func (e *ExecutionEnv) Remove(ctx context.Context, p string, o *env.RemoveOptions) error {
	p = e.resolve(p)
	return fileAction(ctx, p, func() error {
		info, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) && o != nil && o.Force {
			return nil
		}
		if err != nil {
			return err
		}
		if o != nil && o.Recursive {
			return os.RemoveAll(p)
		}
		if info.IsDir() {
			return syscall.EISDIR
		}
		err = os.Remove(p)
		if errors.Is(err, os.ErrNotExist) && o != nil && o.Force {
			return nil
		}
		return err
	})
}
func (*ExecutionEnv) CreateTempDir(ctx context.Context, prefix *string) (string, error) {
	pattern := "tmp-"
	if prefix != nil {
		pattern = *prefix
	}
	return fileOp(ctx, "", func() (string, error) { return os.MkdirTemp("", pattern+"*") })
}
func (e *ExecutionEnv) CreateTempFile(ctx context.Context, opts *env.CreateTempFileOptions) (string, error) {
	if opts == nil {
		opts = &env.CreateTempFileOptions{}
	}
	dir, err := e.CreateTempDir(ctx, nil)
	if err != nil {
		return "", err
	}
	id := uuid.NewV4()
	p := filepath.Join(dir, opts.Prefix+hex.EncodeToString(id[:])+opts.Suffix)
	if err := fileAction(ctx, p, func() error { return os.WriteFile(p, nil, 0o600) }); err != nil {
		_ = os.Remove(dir)
		return "", err
	}
	return p, nil
}
func (e *ExecutionEnv) ListFiles(_ context.Context, p string, _ *env.ListFilesOptions) (env.FileListing, error) {
	// The upstream Node environment leaves this optional accelerator undefined.
	return env.FileListing{}, env.NewFileError(env.FileErrorNotSupported, "Use directory traversal", e.resolve(p), nil)
}
func (e *ExecutionEnv) OpenFileSearch(_ context.Context, p string, _ *env.FileSearchOptions) (env.FileSearch, error) {
	return nil, env.NewFileError(env.FileErrorNotSupported, "File search unavailable", e.resolve(p), nil)
}
