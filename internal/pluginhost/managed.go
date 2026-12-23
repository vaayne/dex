package pluginhost

import (
	"context"
	"database/sql"
	"encoding/json/v2"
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
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/plugins/sdk"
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
	s.sourceRoot = root
	if err := watcher.Add(s.sourceDir); err != nil {
		_ = root.Close()
		_ = watcher.Close()
		s.sourceRoot = nil
		return err
	}
	if err := s.scanSources(ctx, watcher, nil); err != nil {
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
	dirty := map[string]bool{}
	fullScan := false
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
				dirty[name] = true
				timer.Reset(sourceDebounce)
			}
		case err, open := <-watcher.Errors:
			if !open {
				return
			}
			slog.WarnContext(ctx, "watch plugin sources", "error", err)
			fullScan = true
			timer.Reset(sourceDebounce)
		case <-timer.C:
			s.draftMu.Lock()
			if fullScan {
				dirty = nil
			}
			err := s.scanSources(ctx, watcher, dirty)
			s.draftMu.Unlock()
			if err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "reload plugin sources", "error", err)
			}
			dirty = map[string]bool{}
			fullScan = false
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
		drafts, err := s.listDrafts(ctx)
		if err != nil {
			return err
		}
		for _, draft := range drafts {
			names[draft.Name] = true
		}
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

func (s *Service) gatherSource(name string, watch func(string) error) (string, map[string]string, error) {
	root := s.sourceRoot
	files := map[string]string{}
	var entry string
	for _, candidate := range []string{name, name + ".ts", name + ".js"} {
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

func (s *Service) listDrafts(ctx context.Context) ([]api.PluginReloadStatus, error) {
	rows, err := s.q.ListPluginDrafts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.PluginReloadStatus, 0, len(rows))
	for _, state := range rows {
		var status api.PluginReloadStatus
		if err := json.Unmarshal([]byte(state), &status); err != nil {
			return nil, err
		}
		out = append(out, status)
	}
	return out, nil
}

func saveDraft(ctx context.Context, q *sqlc.Queries, status api.PluginReloadStatus) error {
	data, err := json.Marshal(status)
	if err != nil {
		return err
	}
	return q.SavePluginDraft(ctx, sqlc.SavePluginDraftParams{Name: status.Name, State: string(data)})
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
	if err == nil {
		status.ActiveDigest = new(prior.Digest)
		manifest, err := parseManifest([]byte(prior.Manifest))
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
			return status, s.q.DeletePluginDraft(ctx, name)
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
			addsSourceHandler(pkg.view.Manifest, prior.Manifest)):
			status.Status = "pending"
		default:
			status.Status = "active"
			status.ActiveDigest = new(pkg.view.Digest)
			status.ApprovedPermissions = &pkg.view.Permissions
			return status, s.activatePackage(ctx, pkg, &status)
		}
	}
	return status, saveDraft(ctx, s.q, status)
}

func addsSourceHandler(candidate api.PluginManifest, prior string) bool {
	previous, _ := parseManifest([]byte(prior))
	before, after := sourceHandlers(previous), sourceHandlers(candidate)
	return after.Webhook && !before.Webhook || after.Poll && !before.Poll
}

func (s *Service) ReadSourceFile(_ context.Context, file string) (api.PluginSourceFile, error) {
	if s == nil {
		return api.PluginSourceFile{}, ErrUnavailable
	}
	if file == "builtin/sdk/index.d.ts" {
		return api.PluginSourceFile{Path: file, Content: sdk.Types, ReadOnly: true}, nil
	}
	plugin, name, builtin := strings.Cut(strings.TrimPrefix(file, "builtin/"), "/")
	if strings.HasPrefix(file, "builtin/") && builtin && name == "index.ts" {
		if body, ok := s.builtinSources[plugin]; ok {
			return api.PluginSourceFile{Path: file, Content: body, ReadOnly: true}, nil
		}
		return api.PluginSourceFile{}, sql.ErrNoRows
	}
	if !validManagedFile(file) {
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

func validManagedFile(file string) bool {
	name, ok := managedName(file)
	_, supported := sourceLoader(file)
	return ok && supported && name != "builtin"
}

func (s *Service) WriteSourceFile(ctx context.Context, file, content string) (api.PluginReloadStatus, error) {
	if err := s.require(); err != nil {
		return api.PluginReloadStatus{}, err
	}
	s.draftMu.Lock()
	defer s.draftMu.Unlock()
	return s.writeSourceFile(ctx, file, content)
}

func (s *Service) EditSourceFile(ctx context.Context, file, oldText, newText string) (api.PluginReloadStatus, error) {
	s.draftMu.Lock()
	defer s.draftMu.Unlock()
	if err := s.canWriteSource(file); err != nil {
		return api.PluginReloadStatus{}, err
	}
	body, err := readRootSource(s.sourceRoot, file, maxPackage)
	if err != nil {
		return api.PluginReloadStatus{}, err
	}
	offset := strings.Index(body, oldText)
	if oldText == "" || offset < 0 || strings.Contains(body[offset+1:], oldText) {
		return api.PluginReloadStatus{}, invalid("oldText must match exactly once")
	}
	return s.writeSourceFile(ctx, file, strings.Replace(body, oldText, newText, 1))
}

func (s *Service) canWriteSource(file string) error {
	if s.sourceRoot == nil {
		return ErrUnavailable
	}
	if strings.HasPrefix(file, "builtin/") {
		return invalid("built-in sources are read-only")
	}
	if !validManagedFile(file) {
		return invalid("use a managed relative .ts or .js path")
	}
	name, _ := managedName(file)
	if _, reserved := s.builtins[name]; reserved {
		return invalid("built-in sources are read-only")
	}
	return checkSourceAncestors(s.sourceRoot, file)
}

func (s *Service) writeSourceFile(ctx context.Context, file, content string) (api.PluginReloadStatus, error) {
	if err := s.canWriteSource(file); err != nil {
		return api.PluginReloadStatus{}, err
	}
	if len(content) > maxPackage || !utf8.ValidString(content) {
		return api.PluginReloadStatus{}, invalid("source must be UTF-8 and at most 5 MiB")
	}
	root := s.sourceRoot
	info, err := root.Lstat(file)
	if err == nil && !info.Mode().IsRegular() {
		return api.PluginReloadStatus{}, invalid("source path must be a regular file")
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return api.PluginReloadStatus{}, err
	}
	if err := root.MkdirAll(path.Dir(file), 0700); err != nil {
		return api.PluginReloadStatus{}, err
	}
	tmp := path.Join(path.Dir(file), ".dex-"+uuid.New().String())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return api.PluginReloadStatus{}, err
	}
	defer func() { _ = root.Remove(tmp) }()
	_, err = f.WriteString(content)
	if err := errors.Join(err, f.Close()); err != nil {
		return api.PluginReloadStatus{}, err
	}
	if err := root.Rename(tmp, file); err != nil {
		return api.PluginReloadStatus{}, err
	}
	name, _ := managedName(file)
	return s.reloadDraft(ctx, name, "", nil)
}

func (s *Service) DeleteSourceFile(ctx context.Context, file string) (api.PluginReloadStatus, error) {
	if err := s.require(); err != nil {
		return api.PluginReloadStatus{}, err
	}
	s.draftMu.Lock()
	defer s.draftMu.Unlock()
	if err := s.canWriteSource(file); err != nil {
		return api.PluginReloadStatus{}, err
	}
	root := s.sourceRoot
	info, err := root.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return api.PluginReloadStatus{}, sql.ErrNoRows
	}
	if err != nil {
		return api.PluginReloadStatus{}, err
	}
	if !info.Mode().IsRegular() {
		return api.PluginReloadStatus{}, invalid("source path must be a regular file")
	}
	if err := root.Remove(file); err != nil {
		return api.PluginReloadStatus{}, err
	}
	name, _ := managedName(file)
	return s.reloadDraft(ctx, name, "", nil)
}

func (s *Service) writeSourceDirectory(ctx context.Context, name string, files map[string]string) (api.PluginReloadStatus, error) {
	var zero api.PluginReloadStatus
	if err := s.require(); err != nil {
		return zero, err
	}
	if !pluginName.MatchString(name) || name == "builtin" {
		return zero, invalid("use a managed plugin name")
	}
	_, ts := files["index.ts"]
	_, js := files["index.js"]
	if ts == js || len(files) > maxSourceFiles {
		return zero, invalid("supply up to 128 files with exactly one index.ts or index.js")
	}
	dirs := map[string]bool{}
	total := 0
	for file, body := range files {
		total += len(body)
		_, supported := sourceLoader(file)
		if !validSourcePath(name+"/"+file) || !supported || !utf8.ValidString(body) || total > maxPackage {
			return zero, invalid("source requires relative .ts or .js paths and up to 5 MiB of UTF-8 text")
		}
		for dir := path.Dir(file); dir != "."; dir = path.Dir(dir) {
			if _, conflict := files[dir]; conflict {
				return zero, invalid("a source path cannot be both a file and a directory")
			}
			dirs[dir] = true
		}
	}
	if 1+len(files)+len(dirs) > 2*maxSourceFiles {
		return zero, invalid("plugin tree exceeds its size limit")
	}
	s.draftMu.Lock()
	defer s.draftMu.Unlock()
	if s.sourceRoot == nil {
		return zero, ErrUnavailable
	}
	if _, reserved := s.builtins[name]; reserved {
		return zero, invalid("built-in sources are read-only")
	}
	finish, err := s.replaceSourceTree(name, name, files)
	if err != nil {
		return zero, err
	}
	status, err := s.reloadDraft(ctx, name, "", nil)
	return status, errors.Join(err, finish(err == nil))
}

// stageSourceRemoval hides the draft from the watcher until the database change commits.
func (s *Service) stageSourceRemoval(name string) (func(bool) error, error) {
	root := s.sourceRoot
	if _, builtin := s.builtins[name]; builtin || root == nil {
		return func(bool) error { return nil }, nil
	}
	var files []string
	for _, file := range []string{name, name + ".ts", name + ".js"} {
		if _, err := root.Lstat(file); err == nil {
			files = append(files, file)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	if len(files) == 0 {
		return func(bool) error { return nil }, nil
	}
	staging := ".deleted-" + uuid.New().String()
	if err := root.Mkdir(staging, 0700); err != nil {
		return nil, err
	}
	var moved []string
	finish := func(commit bool) error {
		if !commit {
			var rollbackErr error
			for _, file := range moved {
				rollbackErr = errors.Join(rollbackErr, root.Rename(path.Join(staging, file), file))
			}
			if rollbackErr != nil {
				return rollbackErr
			}
		}
		return root.RemoveAll(staging)
	}
	for _, file := range files {
		if err := root.Rename(file, path.Join(staging, file)); err != nil {
			return nil, errors.Join(err, finish(false))
		}
		moved = append(moved, file)
	}
	return finish, nil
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
	finish, err := s.replaceSourceTree(name, target, files)
	if err != nil {
		return zero, err
	}
	actual, tree, err := s.gatherSource(name, nil)
	if err != nil || actual != entry || !maps.Equal(tree, files) {
		return zero, errors.Join(invalid("invalid plugin source tree"), err, finish(false))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.activatePackage(ctx, pkg, &status); err != nil {
		return zero, errors.Join(err, finish(false))
	}
	if err := finish(true); err != nil {
		return zero, err
	}
	return s.installedByName(ctx, name)
}

// replaceSourceTree stages every file before changing the managed draft.
// The caller holds draftMu through the reload and calls finish to settle the swap.
func (s *Service) replaceSourceTree(name, target string, files map[string]string) (func(bool) error, error) {
	root := s.sourceRoot
	stage := ".upload-" + uuid.New().String()
	if err := root.Mkdir(stage, 0700); err != nil {
		return nil, err
	}
	discard := func(err error) error { return errors.Join(err, root.RemoveAll(stage)) }
	for file, body := range files {
		if target == name {
			file = path.Join(name, file)
		}
		tmp := path.Join(stage, file)
		if err := root.MkdirAll(path.Dir(tmp), 0700); err != nil {
			return nil, discard(err)
		}
		if err := root.WriteFile(tmp, []byte(body), 0600); err != nil {
			return nil, discard(err)
		}
	}
	finish, err := s.stageSourceRemoval(name)
	if err != nil {
		return nil, discard(err)
	}
	staged := path.Join(stage, target)
	if err := root.Rename(staged, target); err != nil {
		return nil, discard(errors.Join(err, finish(false)))
	}
	return func(commit bool) error {
		if !commit {
			if err := root.Rename(target, staged); err != nil {
				return discard(err)
			}
		}
		return discard(finish(commit))
	}, nil
}
