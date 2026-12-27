package node

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/vaayne/dex/harness/env"
)

func (e *ExecutionEnv) OpenDirReader(ctx context.Context, path string) (env.DirReader, error) {
	path = e.resolve(path)
	return fileOp(ctx, path, func() (env.DirReader, error) {
		dir, err := openDirectory(path)
		if err != nil {
			return nil, err
		}
		return &pages{dir: dir}, nil
	})
}

type pages struct {
	dir  *os.File
	once sync.Once
}

func (p *pages) Close(context.Context) error {
	var err error
	p.once.Do(func() { err = p.dir.Close() })
	return fileError(p.dir.Name(), err)
}

func (p *pages) Next(ctx context.Context, limit int) (env.DirPage, error) {
	return fileOp(ctx, p.dir.Name(), func() (env.DirPage, error) {
		if limit <= 0 {
			return env.DirPage{}, os.ErrInvalid
		}
		entries, err := p.dir.ReadDir(limit)
		if err != nil && !errors.Is(err, io.EOF) {
			return env.DirPage{}, err
		}
		page := env.DirPage{Done: errors.Is(err, io.EOF)}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return env.DirPage{}, err
			}
			info, err := entry.Info()
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return env.DirPage{}, err
			}
			if item, err := toInfo(filepath.Join(p.dir.Name(), entry.Name()), info); err == nil {
				page.Entries = append(page.Entries, item)
			}
		}
		return page, nil
	})
}
