package node

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"syscall"

	"github.com/vaayne/dex/harness/durable/env"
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
