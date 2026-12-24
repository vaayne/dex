package pluginhost

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/fsnotify/fsnotify"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/plugins"
)

const sourceDebounce = 250 * time.Millisecond

// StartSources scans existing drafts before starting the debounced watcher.
func (s *Service) StartSources(ctx context.Context) error {
	if !s.available() {
		return nil
	}
	s.draftMu.Lock()
	defer s.draftMu.Unlock()
	if s.sourceRoot != nil {
		return nil
	}
	if err := os.MkdirAll(s.sourceDir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(s.sourceDir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("the plugin source root must be a directory")
	}
	root, err := os.OpenRoot(s.sourceDir)
	if err != nil {
		return err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		_ = root.Close()
		return errors.New("the plugin source root changed during startup")
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		_ = root.Close()
		return err
	}
	if err = watcher.Add(s.sourceDir); err == nil {
		s.sourceRoot = root
		err = s.scanSources(ctx, watcher, nil)
	}
	if err != nil {
		_ = root.Close()
		_ = watcher.Close()
		s.sourceRoot = nil
		return err
	}
	watchCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	s.stopSources = func() error {
		stop()
		<-done
		return root.Close()
	}
	go func() {
		defer close(done)
		defer watcher.Close()
		s.watchSources(watchCtx, watcher)
	}()
	return nil
}

func (s *Service) watchSources(ctx context.Context, watcher *fsnotify.Watcher) {
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	dirty := map[string]bool{} // A nil map requests a full rescan.
	for {
		select {
		case <-ctx.Done():
			return
		case event, open := <-watcher.Events:
			if !open {
				return
			}
			relative, err := filepath.Rel(s.sourceDir, event.Name)
			if err != nil {
				continue
			}
			name, ok := managedName(filepath.ToSlash(relative))
			if ok {
				if dirty != nil {
					dirty[name] = true
				}
				timer.Reset(sourceDebounce)
			}
		case err, open := <-watcher.Errors:
			if !open {
				return
			}
			slog.WarnContext(ctx, "watch plugin sources", "error", err)
			dirty = nil
			timer.Reset(sourceDebounce)
		case <-timer.C:
			s.draftMu.Lock()
			err := s.scanSources(ctx, watcher, dirty)
			s.draftMu.Unlock()
			if err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "reload plugin sources", "error", err)
			}
			dirty = map[string]bool{}
		}
	}
}

// scanSources runs under the management lock.
func (s *Service) scanSources(ctx context.Context, watcher *fsnotify.Watcher, names map[string]bool) error {
	if names == nil {
		names = map[string]bool{}
		entries, err := fs.ReadDir(s.sourceRoot.FS(), ".")
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if name, ok := managedName(entry.Name()); ok {
				names[name] = true
			}
		}
		installed, err := s.q.ListInstalledPlugins(ctx)
		if err != nil {
			return err
		}
		for _, plugin := range installed {
			if _, builtin := s.builtins[plugin.Name]; !builtin {
				names[plugin.Name] = true
			}
		}
		s.mu.RLock()
		for name := range s.reloads {
			names[name] = true
		}
		s.mu.RUnlock()
	}
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(names)) {
		_, err := s.reloadDraft(ctx, name, "", func(dir string) error {
			return watcher.Add(filepath.Join(s.sourceDir, filepath.FromSlash(dir)))
		})
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func managedName(file string) (string, bool) {
	if !validSourcePath(file) {
		return "", false
	}
	top, _, nested := strings.Cut(file, "/")
	if !nested {
		if _, ok := sourceLoader(top); ok {
			top = strings.TrimSuffix(top, path.Ext(top))
		}
	}
	return top, pluginName.MatchString(top)
}

func sourceRoots(name string) [3]string {
	return [3]string{name, name + ".ts", name + ".js"}
}

func (s *Service) gatherSource(name string, watch func(string) error) (string, map[string]string, error) {
	root := s.sourceRoot
	files := map[string]string{}
	var entry string
	for _, candidate := range sourceRoots(name) {
		info, err := root.Lstat(candidate)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", files, err
		}
		if entry != "" {
			return "", files, errors.New("multiple source roots use this plugin name")
		}
		if candidate == name && !info.IsDir() || candidate != name && !info.Mode().IsRegular() {
			return "", files, errors.New("plugin sources must be regular files or directories")
		}
		entry = candidate
	}
	if entry == "" {
		return "", files, fs.ErrNotExist
	}
	if entry != name {
		body, err := readRootSource(root, entry, maxPackage)
		if err == nil {
			files[entry] = body
		}
		return entry, files, err
	}
	total := 0
	visited := 0
	err := fs.WalkDir(root.FS(), name, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		visited++
		if visited > 2*maxSourceFiles || !validSourcePath(file) || !d.IsDir() && !d.Type().IsRegular() {
			return errors.New("plugin tree exceeds its size limit or contains a special file")
		}
		if d.IsDir() {
			if watch != nil {
				return watch(file)
			}
			return nil
		}
		if _, ok := sourceLoader(file); !ok {
			return nil
		}
		body, err := readRootSource(root, file, maxPackage-total)
		if err != nil {
			return err
		}
		total += len(body)
		files[strings.TrimPrefix(file, name+"/")] = body
		return nil
	})
	if err != nil {
		return "", files, err
	}
	_, ts := files["index.ts"]
	_, js := files["index.js"]
	if ts == js {
		return "", files, errors.New("a source directory requires exactly one index.ts or index.js")
	}
	if ts {
		return "index.ts", files, nil
	}
	return "index.js", files, nil
}

func readRootSource(root *os.Root, file string, limit int) (string, error) {
	if err := checkSourceAncestors(root, file); err != nil {
		return "", err
	}
	info, err := root.Lstat(file)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > int64(limit) {
		return "", errors.New("expected a regular source file within the size limit")
	}
	f, err := root.OpenFile(file, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return "", err
	}
	if stat, ok := opened.Sys().(*syscall.Stat_t); ok && stat.Nlink != 1 {
		return "", errors.New("source file must not have hard links")
	}
	if !os.SameFile(info, opened) {
		return "", errors.New("source file changed during the read")
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return "", err
	}
	if len(data) > limit || !utf8.Valid(data) {
		return "", errors.New("source file exceeds the size limit or is not UTF-8")
	}
	return string(data), nil
}

func checkSourceAncestors(root *os.Root, file string) error {
	for dir := path.Dir(file); dir != "."; dir = path.Dir(dir) {
		info, err := root.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return invalid("source path contains a link or non-directory")
		}
	}
	return nil
}

func (s *Service) reloadDraft(ctx context.Context, name, approved string, watch func(string) error) (api.PluginReloadStatus, error) {
	status := api.PluginReloadStatus{Name: name, Files: []string{}}
	entry, files, buildErr := s.gatherSource(name, watch)
	for _, file := range slices.Sorted(maps.Keys(files)) {
		if entry != name+".ts" && entry != name+".js" {
			file = name + "/" + file
		}
		status.Files = append(status.Files, file)
	}
	var pkg bundle
	_, reserved := s.builtins[name]
	switch {
	case reserved || name == "builtin":
		buildErr = errors.New("this plugin name belongs to a read-only built-in")
	case buildErr == nil:
		pkg, buildErr = s.compileSource(ctx, entry, files)
		if buildErr == nil && pkg.view.Manifest.Name != name {
			buildErr = fmt.Errorf("the declaration name must match %q", name)
		}
	}
	if approved != "" && (buildErr != nil || pkg.view.Digest != approved) {
		return status, ErrConflict
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prior, err := s.q.GetInstalledPlugin(ctx, name)
	var manifest api.PluginManifest
	if err == nil {
		status.ActiveDigest = new(prior.Digest)
		manifest, err = parseManifest([]byte(prior.Manifest))
		if err != nil {
			return status, err
		}
		status.ApprovedPermissions = new(permissions(manifest))
	} else if !errors.Is(err, sql.ErrNoRows) {
		return status, err
	}
	switch {
	case errors.Is(buildErr, fs.ErrNotExist):
		status.Status = "missing"
		if status.ActiveDigest == nil {
			delete(s.reloads, name)
			return status, nil
		}
	case buildErr != nil:
		status.Status, status.Error = "error", new(buildErr.Error())
	default:
		status.Candidate = &pkg.view
		switch {
		case status.ActiveDigest != nil && *status.ActiveDigest == pkg.view.Digest:
			status.Status = "active"
		case approved == "" && status.ApprovedPermissions != nil && (!subsetSources(pkg.view.Permissions, *status.ApprovedPermissions) ||
			!subsetTools(pkg.view.Permissions, *status.ApprovedPermissions) ||
			addsSourceHandler(pkg.view.Manifest, manifest)):
			status.Status = "pending"
		default:
			status.Status = "active"
			status.ActiveDigest = new(pkg.view.Digest)
			status.ApprovedPermissions = &pkg.view.Permissions
			if err := s.activatePackage(ctx, pkg); err != nil {
				return status, err
			}
		}
	}
	s.reloads[name] = status
	return status, nil
}

func addsSourceHandler(candidate, previous api.PluginManifest) bool {
	before, after := sourceHandlers(previous), sourceHandlers(candidate)
	return after.Webhook && !before.Webhook || after.Poll && !before.Poll
}

func (s *Service) ReadSourceFile(_ context.Context, file string) (api.PluginSourceFile, error) {
	if s == nil {
		return api.PluginSourceFile{}, ErrUnavailable
	}
	if file == "builtin/sdk.d.ts" {
		return api.PluginSourceFile{Path: file, Content: plugins.SDK, ReadOnly: true}, nil
	}
	if rest, ok := strings.CutPrefix(file, "builtin/"); ok && strings.HasSuffix(rest, ".ts") && !strings.Contains(rest, "/") {
		plugin := strings.TrimSuffix(rest, ".ts")
		if body, ok := s.builtinSources[plugin]; ok {
			return api.PluginSourceFile{Path: file, Content: body, ReadOnly: true}, nil
		}
		return api.PluginSourceFile{}, sql.ErrNoRows
	}
	if _, ok := managedFile(file); !ok {
		return api.PluginSourceFile{}, invalid("use a relative .ts or .js path")
	}
	s.draftMu.RLock()
	defer s.draftMu.RUnlock()
	if s.sourceRoot == nil {
		return api.PluginSourceFile{}, ErrUnavailable
	}
	body, err := readRootSource(s.sourceRoot, file, maxPackage)
	if errors.Is(err, fs.ErrNotExist) {
		err = sql.ErrNoRows
	}
	return api.PluginSourceFile{Path: file, Content: body}, err
}

func managedFile(file string) (string, bool) {
	name, ok := managedName(file)
	_, supported := sourceLoader(file)
	return name, ok && supported && name != "builtin"
}

func (s *Service) WriteSourceFile(ctx context.Context, file, content string) (api.PluginReloadStatus, error) {
	return s.changeSource(ctx, file, func(root *os.Root) error { return saveSource(ctx, root, file, content) })
}

func (s *Service) EditSourceFile(ctx context.Context, file, oldText, newText string) (api.PluginReloadStatus, error) {
	return s.changeSource(ctx, file, func(root *os.Root) error {
		body, err := readRootSource(root, file, maxPackage)
		if err != nil {
			return err
		}
		offset := strings.Index(body, oldText)
		if oldText == "" || offset < 0 || strings.Contains(body[offset+1:], oldText) {
			return invalid("oldText must match exactly once")
		}
		return saveSource(ctx, root, file, strings.Replace(body, oldText, newText, 1))
	})
}

func (s *Service) DeleteSourceFile(ctx context.Context, file string) (api.PluginReloadStatus, error) {
	return s.changeSource(ctx, file, func(root *os.Root) error {
		err := root.Remove(file)
		if errors.Is(err, fs.ErrNotExist) {
			return sql.ErrNoRows
		}
		return err
	})
}

func (s *Service) changeSource(ctx context.Context, file string, change func(*os.Root) error) (api.PluginReloadStatus, error) {
	var zero api.PluginReloadStatus
	if err := s.require(); err != nil {
		return zero, err
	}
	s.draftMu.Lock()
	defer s.draftMu.Unlock()
	root := s.sourceRoot
	if root == nil {
		return zero, ErrUnavailable
	}
	name, ok := managedFile(file)
	if _, reserved := s.builtins[name]; reserved || strings.HasPrefix(file, "builtin/") {
		return zero, invalid("built-in sources are read-only")
	}
	if !ok {
		return zero, invalid("use a managed relative .ts or .js path")
	}
	if err := checkSourceAncestors(root, file); err != nil {
		return zero, err
	}
	if info, err := root.Lstat(file); err == nil {
		if !info.Mode().IsRegular() {
			return zero, invalid("source path must be a regular file")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return zero, err
	}
	if err := change(root); err != nil {
		return zero, err
	}
	return s.reloadDraft(ctx, name, "", nil)
}

func saveSource(ctx context.Context, root *os.Root, file, content string) error {
	if len(content) > maxPackage || !utf8.ValidString(content) {
		return invalid("source must be UTF-8 and at most 5 MiB")
	}
	dir := path.Dir(file)
	if err := root.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return replaceFile(ctx, root, file, path.Join(dir, ".dex-"+uuid.New().String()), []byte(content))
}

// stageSourceRemoval hides the draft from the watcher until the database change commits.
func (s *Service) stageSourceRemoval(name string) (func(bool) error, error) {
	if _, builtin := s.builtins[name]; builtin || s.sourceRoot == nil {
		return func(bool) error { return nil }, nil
	}
	return s.stageSourceSwap(name, "", nil)
}

// installSources replaces the complete tree under draftMu. The watcher must
// never compile an upload with files left over from a previous version.
func (s *Service) installSources(ctx context.Context, pkg bundle, entry string, files map[string]string) (api.InstalledPlugin, error) {
	var zero api.InstalledPlugin
	name := pkg.view.Manifest.Name
	if name == "builtin" {
		return zero, invalid("reserved plugin name")
	}
	target := name
	if entry != "index.ts" && entry != "index.js" {
		if len(files) != 1 || entry != name+path.Ext(entry) {
			return zero, invalid("use the plugin name as the filename or provide index.ts or index.js")
		}
		target = entry
	}
	status := api.PluginReloadStatus{Name: name, Status: "active", ActiveDigest: &pkg.view.Digest, Candidate: &pkg.view, ApprovedPermissions: &pkg.view.Permissions}
	for _, file := range slices.Sorted(maps.Keys(files)) {
		if target == name {
			file = path.Join(name, file)
		}
		status.Files = append(status.Files, file)
	}
	finish, err := s.stageSourceSwap(name, target, files)
	if err != nil {
		return zero, err
	}
	actual, tree, err := s.gatherSource(name, nil)
	if err != nil || actual != entry || !maps.Equal(tree, files) {
		return zero, errors.Join(invalid("invalid plugin source tree"), err, finish(false))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.activatePackage(ctx, pkg); err != nil {
		return zero, errors.Join(err, finish(false))
	}
	s.reloads[name] = status
	if err := finish(true); err != nil {
		return zero, err
	}
	return s.installedByName(ctx, name)
}

// stageSourceSwap stages replacement files before moving the previous draft.
// The caller holds draftMu until finish settles the swap.
func (s *Service) stageSourceSwap(name, target string, files map[string]string) (func(bool) error, error) {
	root := s.sourceRoot
	stage := ".upload-" + uuid.New().String()
	staged := path.Join(stage, ".new")
	var moved []string
	published := false
	var old []string
	for _, file := range sourceRoots(name) {
		if _, err := root.Lstat(file); err == nil {
			old = append(old, file)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	if target == "" && len(old) == 0 {
		return func(bool) error { return nil }, nil
	}
	if err := root.Mkdir(stage, 0700); err != nil {
		return nil, err
	}
	finish := func(commit bool) error {
		if !commit {
			if published {
				if err := root.Rename(target, staged); err != nil {
					return err
				}
			}
			var rollbackErr error
			for _, file := range moved {
				rollbackErr = errors.Join(rollbackErr, root.Rename(path.Join(stage, file), file))
			}
			if rollbackErr != nil {
				return rollbackErr
			}
		}
		return root.RemoveAll(stage)
	}
	for file, body := range files {
		tmp := staged
		if target == name {
			tmp = path.Join(staged, file)
			if err := root.MkdirAll(path.Dir(tmp), 0700); err != nil {
				return nil, errors.Join(err, finish(false))
			}
		}
		if err := root.WriteFile(tmp, []byte(body), 0600); err != nil {
			return nil, errors.Join(err, finish(false))
		}
	}
	for _, file := range old {
		if err := root.Rename(file, path.Join(stage, file)); err != nil {
			return nil, errors.Join(err, finish(false))
		}
		moved = append(moved, file)
	}
	if target != "" {
		if err := root.Rename(staged, target); err != nil {
			return nil, errors.Join(err, finish(false))
		}
		published = true
	}
	return finish, nil
}
