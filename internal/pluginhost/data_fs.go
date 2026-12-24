package pluginhost

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"
)

const pluginDataDir = "plugin-data"
const dataTempFile = ".dex-write"

type DataFileEntry struct {
	Path      string    `json:"path"`
	Size      int64     `json:"size"`
	UpdatedAt time.Time `json:"updatedAt"`
	IsDir     bool      `json:"isDir"`
}

type DataChunk struct {
	Data       []byte `json:"data"`
	NextOffset int64  `json:"nextOffset"`
	EOF        bool   `json:"eof"`
}

func validDataPath(name string, allowRoot bool) bool {
	if name == "." {
		return allowRoot
	}
	if len(name) > 1024 || !fs.ValidPath(name) || strings.ContainsAny(name, `\:<>|"*?`) {
		return false
	}
	if strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == 127 }) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if len(part) > 255 || strings.EqualFold(part, dataTempFile) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
	}
	_, err := filepath.Localize(name)
	return err == nil
}

func dataFileType(info fs.FileInfo) bool {
	return info.IsDir() || info.Mode().IsRegular()
}

// checkDataPath rejects links and special files in every path component. Root
// also confines each operation if a local process replaces a checked directory.
func checkDataPath(root *os.Root, name string) (fs.FileInfo, error) {
	full := ""
	var info fs.FileInfo
	for part := range strings.SplitSeq(name, "/") {
		full = path.Join(full, part)
		var err error
		info, err = root.Lstat(full)
		if err != nil {
			return nil, err
		}
		if !dataFileType(info) {
			return nil, invalid("plugin data paths require regular files or directories")
		}
	}
	return info, nil
}

func openDataDir(root *os.Root, name string) (*os.Root, error) {
	// Mkdir reports the existing object even if it is a link to a directory.
	if err := root.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	info, err := checkDataPath(root, name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, invalid("plugin data root must be a directory")
	}
	return root.OpenRoot(name)
}

func (s *DataStore) withFiles(ctx context.Context, plugin, name string, allowRoot bool, run func(*os.Root) error) error {
	if !validDataPath(name, allowRoot) {
		return invalid("invalid plugin data path")
	}
	s.fsMu.Lock()
	defer s.fsMu.Unlock()
	if err := s.requireInstalled(ctx, plugin); err != nil {
		return err
	}
	base, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = base.Close() }()
	data, err := openDataDir(base, pluginDataDir)
	if err != nil {
		return err
	}
	defer func() { _ = data.Close() }()
	root, err := openDataDir(data, plugin)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return run(root)
}

// ReadFile returns at most limit bytes. Offset and limit are byte counts. A zero
// limit selects 64 KiB. Read past the end returns an empty final chunk.
func (s *DataStore) ReadFile(ctx context.Context, plugin, name string, offset, limit int64) (DataChunk, error) {
	if offset < 0 || limit < 0 || limit > MaxDataChunkBytes {
		return DataChunk{}, invalid("invalid plugin file offset or limit")
	}
	if limit == 0 {
		limit = defaultDataChunkBytes
	}
	return s.readFile(ctx, plugin, name, offset, limit, false)
}

func (s *DataStore) readFile(ctx context.Context, plugin, name string, offset, limit int64, complete bool) (DataChunk, error) {
	var result DataChunk
	err := s.withFiles(ctx, plugin, name, false, func(root *os.Root) error {
		info, err := checkDataPath(root, name)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return invalid("plugin data path must be a file")
		}
		file, err := root.Open(name)
		if err != nil {
			return err
		}
		defer func() { _ = file.Close() }()
		info, err = file.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return invalid("plugin data path must be a file")
		}
		if complete && info.Size() > limit {
			return invalid("plugin data file exceeds the read limit")
		}
		length := min(limit, max(0, info.Size()-offset))
		result.Data = make([]byte, length)
		n, err := file.ReadAt(result.Data, offset)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		result.Data = result.Data[:n]
		result.NextOffset = offset + int64(n)
		result.EOF = result.NextOffset >= info.Size() || errors.Is(err, io.EOF)
		return nil
	})
	return result, err
}

func (s *DataStore) ReadBytes(ctx context.Context, plugin, name string) ([]byte, error) {
	result, err := s.readFile(ctx, plugin, name, 0, MaxDataChunkBytes, true)
	return result.Data, err
}

func (s *DataStore) ReadText(ctx context.Context, plugin, name string) (string, error) {
	data, err := s.ReadBytes(ctx, plugin, name)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(data) {
		return "", invalid("plugin data file is not valid UTF-8")
	}
	return string(data), nil
}

func (s *DataStore) WriteText(ctx context.Context, plugin, name, value string) error {
	if !utf8.ValidString(value) {
		return invalid("plugin data text is not valid UTF-8")
	}
	return s.WriteBytes(ctx, plugin, name, []byte(value))
}

func dataFileUsage(ctx context.Context, root *os.Root, countBytes bool) (int64, int64, error) {
	var size, entries int64
	err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." || strings.EqualFold(name, dataTempFile) && !d.IsDir() {
			return nil
		}
		entries++
		if countBytes && d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			size += info.Size()
		}
		return nil
	})
	return size, entries, err
}

// WriteBytes replaces a file atomically. Create its parent directories with Mkdir.
func (s *DataStore) WriteBytes(ctx context.Context, plugin, name string, value []byte) error {
	if int64(len(value)) > s.limits.FileBytes {
		return ErrDataQuota
	}
	return s.withFiles(ctx, plugin, name, false, func(root *os.Root) error {
		if _, err := checkDataPath(root, path.Dir(name)); err != nil {
			return err
		}
		info, err := checkDataPath(root, name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		used, entries, err := dataFileUsage(ctx, root, true)
		if err != nil {
			return err
		}
		if info == nil {
			entries++
		} else {
			if !info.Mode().IsRegular() {
				return invalid("plugin data path must be a file")
			}
			used -= info.Size()
		}
		if used+int64(len(value)) > s.limits.FileBytes || entries > s.limits.FileEntries {
			return ErrDataQuota
		}
		// Stage inside the Plugin root so a failed write preserves the previous file.
		if err := root.Remove(dataTempFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return replaceFile(ctx, root, name, dataTempFile, value)
	})
}

func replaceFile(ctx context.Context, root *os.Root, name, tmp string, value []byte) error {
	file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(tmp) }()
	_, err = file.Write(value)
	if err := errors.Join(err, file.Close(), ctx.Err()); err != nil {
		return err
	}
	return root.Rename(tmp, name)
}

func (s *DataStore) Mkdir(ctx context.Context, plugin, name string) error {
	return s.withFiles(ctx, plugin, name, false, func(root *os.Root) error {
		_, entries, err := dataFileUsage(ctx, root, false)
		if err != nil {
			return err
		}
		full := ""
		for part := range strings.SplitSeq(name, "/") {
			full = path.Join(full, part)
			info, err := root.Lstat(full)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				entries++
			case err != nil:
				return err
			case !dataFileType(info):
				return invalid("plugin data paths require regular files or directories")
			case !info.IsDir():
				return invalid("plugin data path must be a directory")
			}
		}
		if entries > s.limits.FileEntries {
			return ErrDataQuota
		}
		return root.MkdirAll(name, 0o700)
	})
}

func describeDataFile(name string, info fs.FileInfo) DataFileEntry {
	entry := DataFileEntry{Path: name, UpdatedAt: info.ModTime().UTC(), IsDir: info.IsDir()}
	if !entry.IsDir {
		entry.Size = info.Size()
	}
	return entry
}

func (s *DataStore) Stat(ctx context.Context, plugin, name string) (DataFileEntry, error) {
	var entry DataFileEntry
	err := s.withFiles(ctx, plugin, name, true, func(root *os.Root) error {
		info, err := checkDataPath(root, name)
		if err != nil {
			return err
		}
		entry = describeDataFile(name, info)
		return nil
	})
	return entry, err
}

// ListFiles lists the immediate children of a directory. Use "." for the root.
func (s *DataStore) ListFiles(ctx context.Context, plugin, name string) ([]DataFileEntry, error) {
	entries := []DataFileEntry{}
	err := s.withFiles(ctx, plugin, name, true, func(root *os.Root) error {
		info, err := checkDataPath(root, name)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return invalid("plugin data path must be a directory")
		}
		children, err := fs.ReadDir(root.FS(), name)
		if err != nil {
			return err
		}
		for _, child := range children {
			full := path.Join(name, child.Name())
			if !validDataPath(full, false) {
				continue
			}
			info, err := child.Info()
			if err != nil {
				return err
			}
			if dataFileType(info) {
				entries = append(entries, describeDataFile(full, info))
			}
		}
		return nil
	})
	return entries, err
}

func (s *DataStore) Remove(ctx context.Context, plugin, name string, recursive bool) error {
	return s.withFiles(ctx, plugin, name, false, func(root *os.Root) error {
		if _, err := checkDataPath(root, name); err != nil {
			return err
		}
		if recursive {
			return root.RemoveAll(name)
		}
		return root.Remove(name)
	})
}

// stageRemoval detaches the old installation's files before the name can be
// reused. The caller holds fsMu until the database transaction has settled.
func (s *DataStore) stageRemoval(plugin string) (func(bool) error, error) {
	base, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = base.Close() }()
	data, err := openDataDir(base, pluginDataDir)
	if err != nil {
		return nil, err
	}
	tmp := ".deleted-" + uuid.New().String()
	if err := data.Rename(plugin, tmp); err != nil {
		_ = data.Close()
		if errors.Is(err, fs.ErrNotExist) {
			return func(bool) error { return nil }, nil
		}
		return nil, err
	}
	return func(commit bool) error {
		defer func() { _ = data.Close() }()
		if commit {
			return data.RemoveAll(tmp)
		}
		return data.Rename(tmp, plugin)
	}, nil
}
