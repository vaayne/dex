package node

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/vaayne/dex/internal/durable/env"
)

func (e *ExecutionEnv) OpenBinaryReader(ctx context.Context, p string, o *env.OpenBinaryReaderOptions) (env.BinaryReader, error) {
	p = e.resolve(p)
	return fileOp(ctx, p, func() (env.BinaryReader, error) {
		noFollow := o != nil && o.NoFollow
		f, err := openBinary(p, noFollow)
		if err != nil {
			if noFollow && (errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK)) {
				return nil, env.NewFileError(env.FileErrorInvalid, "Refusing to follow a symbolic link", p, err)
			}
			return nil, err
		}
		info, err := f.Stat()
		switch {
		case err != nil:
		case info.IsDir():
			err = syscall.EISDIR
		case !info.Mode().IsRegular():
			err = env.NewFileError(env.FileErrorInvalid, "Not a regular file", p, nil)
		default:
			err = ctx.Err()
		}
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		return &binaryReader{file: f, path: p}, nil
	})
}

type binaryReader struct {
	file      *os.File
	path      string
	closeOnce sync.Once
}

func (r *binaryReader) Info(ctx context.Context) (env.FileInfo, error) {
	return fileOp(ctx, r.path, func() (env.FileInfo, error) {
		info, err := r.file.Stat()
		if err != nil {
			return env.FileInfo{}, err
		}
		return toInfo(r.path, info)
	})
}
func (r *binaryReader) Read(ctx context.Context, offset, length int64) ([]byte, error) {
	return fileOp(ctx, r.path, func() ([]byte, error) {
		if offset < 0 || length < 0 || offset > 1<<53-1 || length > 1<<53-1 {
			return nil, os.ErrInvalid
		}
		result := []byte{}
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			nbytes := min(length-int64(len(result)), 1<<20)
			chunk := make([]byte, nbytes)
			n, err := r.file.ReadAt(chunk, offset+int64(len(result)))
			result = append(result, chunk[:n]...)
			if errors.Is(err, io.EOF) || err == nil && int64(len(result)) == length {
				return result, nil
			}
			if err != nil {
				return nil, err
			}
		}
	})
}
func (r *binaryReader) ScanLines(ctx context.Context, o env.ScanLinesOptions) (env.LineScan, error) {
	return fileOp(ctx, r.path, func() (env.LineScan, error) {
		scanner, err := env.NewLineScanner(o.StartLine, o.EndLine)
		if err != nil {
			return env.LineScan{}, env.NewFileError(env.FileErrorInvalid, err.Error(), r.path, err)
		}
		buf := make([]byte, 64*1024)
		for offset := int64(0); ; {
			if err := ctx.Err(); err != nil {
				return env.LineScan{}, err
			}
			n, err := r.file.ReadAt(buf, offset)
			scanner.Push(buf[:n])
			offset += int64(n)
			if errors.Is(err, io.EOF) {
				return scanner.Finish(), nil
			}
			if err != nil {
				return env.LineScan{}, err
			}
		}
	})
}
func (r *binaryReader) Close(context.Context) error {
	r.closeOnce.Do(func() { _ = r.file.Close() })
	return nil
}

type textReader struct {
	file   *os.File
	reader *bufio.Reader
	mu     sync.Mutex
	closed bool
}

func (e *ExecutionEnv) OpenTextLineReader(ctx context.Context, p string) (env.TextLineReader, error) {
	p = e.resolve(p)
	return fileOp(ctx, p, func() (env.TextLineReader, error) {
		f, err := os.Open(p) //nolint:gosec // execution env reads tool-requested file
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			_ = f.Close()
			return nil, err
		}
		return &textReader{file: f, reader: bufio.NewReader(f)}, nil
	})
}
func (r *textReader) ReadLine(ctx context.Context) (*env.TextLine, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return fileOp(ctx, r.file.Name(), func() (*env.TextLine, error) {
		if r.closed {
			return nil, nil
		}
		raw, err := r.reader.ReadString('\n')
		if errors.Is(err, io.EOF) && raw == "" {
			return nil, nil
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		raw, terminated := strings.CutSuffix(raw, "\n")
		if terminated {
			raw = strings.TrimSuffix(raw, "\r")
		}
		var decoder env.RangeDecoder
		return &env.TextLine{Text: decoder.Decode([]byte(raw)) + decoder.Flush(), Terminated: terminated}, nil
	})
}
func (r *textReader) Close(context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed {
		r.closed = true
		_ = r.file.Close()
	}
	return nil
}
func (e *ExecutionEnv) ReadTextLines(ctx context.Context, p string, o *env.ReadTextLinesOptions) ([]string, error) {
	lines := []string{}
	if o != nil && o.MaxLines != nil && *o.MaxLines <= 0 {
		return lines, nil
	}
	r, err := e.OpenTextLineReader(ctx, p)
	if err != nil {
		return nil, err
	}
	defer r.Close(ctx)
	for o == nil || o.MaxLines == nil || len(lines) < *o.MaxLines {
		line, err := r.ReadLine(ctx)
		if err != nil {
			return nil, err
		}
		if line == nil {
			break
		}
		lines = append(lines, line.Text)
	}
	return lines, nil
}

type dirReader struct {
	file         *os.File
	mu           sync.Mutex
	closed, done bool
}

func (e *ExecutionEnv) OpenDirReader(ctx context.Context, p string) (env.DirReader, error) {
	p = e.resolve(p)
	return fileOp(ctx, p, func() (env.DirReader, error) {
		f, err := openDirectory(p, false)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			_ = f.Close()
			return nil, err
		}
		return &dirReader{file: f}, nil
	})
}
func (r *dirReader) Next(ctx context.Context, maxEntries int) (env.DirPage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return fileOp(ctx, r.file.Name(), func() (env.DirPage, error) {
		if r.closed || maxEntries <= 0 {
			return env.DirPage{}, os.ErrInvalid
		}
		page := env.DirPage{Entries: []env.FileInfo{}, Done: r.done}
		for !page.Done && len(page.Entries) < maxEntries {
			if err := ctx.Err(); err != nil {
				return env.DirPage{}, err
			}
			entries, err := r.file.ReadDir(min(128, maxEntries-len(page.Entries)))
			if err != nil && !errors.Is(err, io.EOF) {
				return env.DirPage{}, err
			}
			r.done = errors.Is(err, io.EOF)
			page.Done = r.done
			for _, entry := range entries {
				info, err := entry.Info()
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil {
					return env.DirPage{}, err
				}
				if value, err := toInfo(filepath.Join(r.file.Name(), entry.Name()), info); err == nil {
					page.Entries = append(page.Entries, value)
				}
			}
		}
		return page, nil
	})
}
func (r *dirReader) Close(context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed {
		r.closed = true
		_ = r.file.Close()
	}
	return nil
}
