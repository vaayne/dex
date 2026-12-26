package node

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/vaayne/dex/internal/durable/env"
)

type WatchOptions struct {
	Mode           env.WatchMode
	PollInterval   time.Duration
	MaxDirectories int
}

type fileWatcher struct {
	polling atomic.Bool
	cancel  context.CancelFunc
	done    chan struct{}
}

func (w *fileWatcher) Mode() env.WatchMode {
	if w.polling.Load() {
		return env.WatchPolling
	}
	return env.WatchNative
}

func (w *fileWatcher) Stop(ctx context.Context) error {
	w.cancel()
	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type watchEntry struct {
	info         os.FileInfo
	identityOnly bool
	digest       *[sha256.Size]byte
}

func (a watchEntry) equal(b watchEntry) bool {
	return a.info.Mode().Type() == b.info.Mode().Type() && os.SameFile(a.info, b.info) &&
		(a.identityOnly && b.identityOnly || a.info.Size() == b.info.Size() && a.info.ModTime().Equal(b.info.ModTime())) &&
		(a.digest == nil || b.digest == nil || *a.digest == *b.digest)
}

type watchSnapshot struct {
	entries map[string]watchEntry
	notify  map[string]os.FileInfo
}

type watchPlan struct {
	targets []env.WatchTarget
	limit   int
}

var errWatchBudget = errors.New("watch directory limit exceeded")

func (e *ExecutionEnv) Watch(ctx context.Context, targets []env.WatchTarget, onChange func(env.FileChange)) (env.FileWatcher, error) {
	opts := e.opts.Watch
	if onChange == nil || opts.PollInterval < 0 || opts.MaxDirectories < 0 ||
		opts.Mode != "" && opts.Mode != env.WatchNative && opts.Mode != env.WatchPolling {
		return nil, fileError(e.Cwd(), os.ErrInvalid)
	}
	if opts.PollInterval == 0 {
		opts.PollInterval = 2 * time.Second
	}
	if opts.MaxDirectories == 0 {
		opts.MaxDirectories = 10_000
	}
	plan := watchPlan{targets: slices.Clone(targets), limit: opts.MaxDirectories}
	for i, target := range plan.targets {
		plan.targets[i].Path = e.resolve(target.Path)
		if target.Exclude != nil {
			exclude := *target.Exclude
			exclude.Names = slices.Clone(exclude.Names)
			plan.targets[i].Exclude = &exclude
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	w := &fileWatcher{cancel: cancel, done: make(chan struct{})}
	poll := opts.Mode == env.WatchPolling || opts.Mode == "" && runtime.GOOS == "windows"
	var native *fsnotify.Watcher
	if !poll {
		var err error
		native, err = fsnotify.NewWatcher()
		poll = err != nil
	}
	w.polling.Store(poll)
	initial, err := plan.scan(ctx, poll, nil)
	if err != nil {
		cancel()
		if native != nil {
			_ = native.Close()
		}
		if errors.Is(err, errWatchBudget) {
			return nil, env.NewFileError(env.FileErrorInvalid, err.Error(), "", err)
		}
		return nil, fileError("", err)
	}
	go w.run(ctx, plan, native, initial, opts.PollInterval, onChange)
	return w, nil
}

func (p watchPlan) scan(ctx context.Context, polling bool, previous map[string]watchEntry) (watchSnapshot, error) {
	s := watchSnapshot{entries: map[string]watchEntry{}, notify: map[string]os.FileInfo{}}
	dirs := make(map[string]struct{})
	record := func(path string, info os.FileInfo, identityOnly bool) {
		entry := watchEntry{info: info, identityOnly: identityOnly || info.IsDir()}
		old := previous[path]
		if polling && info.Mode().IsRegular() && !identityOnly && info.Size() <= 256*1024 &&
			(old.digest != nil || time.Since(info.ModTime()) < 5*time.Second) {
			// Limit the read if the file grows between stat and open.
			if file, err := openBinary(path, false); err == nil {
				current, statErr := file.Stat()
				if statErr == nil && current.Mode().IsRegular() && os.SameFile(current, info) {
					if data, err := io.ReadAll(io.LimitReader(file, 256*1024+1)); err == nil {
						entry.digest = new(sha256.Sum256(data))
					}
				}
				_ = file.Close()
			}
		}
		if prior, ok := s.entries[path]; !ok || !identityOnly || prior.identityOnly {
			s.entries[path] = entry
		}
	}
	for _, target := range p.targets {
		if err := ctx.Err(); err != nil {
			return s, err
		}
		for child := target.Path; ; {
			parent := filepath.Dir(child)
			if parent == child {
				break
			}
			if info, err := os.Stat(parent); err == nil {
				record(parent, info, true)
				if info.IsDir() {
					s.notify[parent] = info
				}
			}
			child = parent
		}
		info, err := os.Stat(target.Path)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return s, err
		}
		record(target.Path, info, false)
		s.notify[target.Path] = info
		if !info.IsDir() {
			continue
		}

		var walk func(string, os.FileInfo) error
		walk = func(path string, info os.FileInfo) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			dirs[path] = struct{}{}
			if len(dirs) > p.limit {
				return fmt.Errorf("%w (%d)", errWatchBudget, p.limit)
			}
			s.notify[path] = info
			entries, err := os.ReadDir(path)
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) ||
				path != target.Path && errors.Is(err, os.ErrPermission) {
				return nil
			}
			if err != nil {
				return err
			}
			for _, child := range entries {
				name := child.Name()
				if exclude := target.Exclude; exclude != nil &&
					(exclude.Hidden && strings.HasPrefix(name, ".") || slices.Contains(exclude.Names, name)) {
					continue
				}
				childPath := filepath.Join(path, name)
				childInfo, err := child.Info()
				if err != nil {
					continue
				}
				record(childPath, childInfo, false)
				if target.Recursive && childInfo.IsDir() {
					if err := walk(childPath, childInfo); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if err := walk(target.Path, info); err != nil {
			return s, err
		}
	}
	return s, nil
}

func (w *fileWatcher) run(ctx context.Context, plan watchPlan, native *fsnotify.Watcher, before watchSnapshot, interval time.Duration, onChange func(env.FileChange)) {
	defer close(w.done)
	var events <-chan fsnotify.Event
	var failures <-chan error
	if native != nil {
		defer native.Close()
		events, failures = native.Events, native.Errors
	}
	installed := make(map[string]os.FileInfo)
	tick := time.NewTicker(interval)
	defer tick.Stop()
	pending := make(map[string]struct{})
	refresh := func() bool {
		for {
			if native != nil {
				for path, old := range installed {
					info, ok := before.notify[path]
					if !ok || !os.SameFile(old, info) {
						_ = native.Remove(path)
						delete(installed, path)
					}
				}
			}
			added := false
			if native != nil {
				for path, info := range before.notify {
					if installed[path] != nil {
						continue
					}
					if err := native.Add(path); err != nil {
						if errors.Is(err, os.ErrNotExist) {
							continue
						}
						_ = native.Close()
						native, events, failures = nil, nil, nil
						w.polling.Store(true)
						onChange(env.FileChangeOverflow{})
						break
					}
					installed[path] = info
					added = true
				}
			}
			after, err := plan.scan(ctx, w.polling.Load(), before.entries)
			if err != nil {
				if ctx.Err() != nil {
					return false
				}
				if errors.Is(err, errWatchBudget) {
					onChange(env.FileChangeOverflow{})
					return true
				}
				if fe, ok := errors.AsType[*env.FileError](fileError("", err)); ok {
					onChange(env.FileChangeFailed{Error: fe})
				}
				return false
			}
			for path, entry := range after.entries {
				old, ok := before.entries[path]
				if !ok || !entry.equal(old) {
					plan.report(pending, path)
				}
			}
			for path := range before.entries {
				if _, exists := after.entries[path]; !exists {
					plan.report(pending, path)
				}
			}
			// A scan after adding watches closes the interval before coverage began.
			changedCoverage := !maps.EqualFunc(before.notify, after.notify, os.SameFile)
			before = after
			if !added && !changedCoverage {
				break
			}
		}
		if ctx.Err() != nil {
			return false
		}
		if len(pending) > 0 {
			onChange(env.FileChangePaths{Paths: slices.Sorted(maps.Keys(pending))})
			clear(pending)
		}
		return true
	}

	if !refresh() {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case event, open := <-events:
			if !open {
				events = nil
				continue
			}
			if !plan.covers(event.Name) {
				continue
			}
			if entry, exists := before.entries[event.Name]; exists && !entry.identityOnly {
				plan.report(pending, event.Name)
			}
		case _, open := <-failures:
			if !open {
				failures = nil
				continue
			}
			onChange(env.FileChangeOverflow{})
		}
		if !refresh() {
			return
		}
	}
}

func pathWithin(path, root string) bool {
	return path == root || strings.HasPrefix(path, strings.TrimSuffix(root, string(os.PathSeparator))+string(os.PathSeparator))
}

func (p watchPlan) covers(path string) bool {
	return slices.ContainsFunc(p.targets, func(target env.WatchTarget) bool {
		return pathWithin(path, target.Path) || pathWithin(target.Path, path)
	})
}

func (p watchPlan) report(paths map[string]struct{}, path string) {
	for _, target := range p.targets {
		if pathWithin(path, target.Path) {
			paths[path] = struct{}{}
		} else if pathWithin(target.Path, path) {
			paths[target.Path] = struct{}{}
		}
	}
}
