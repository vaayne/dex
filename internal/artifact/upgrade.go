package artifact

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"uuid"

	"github.com/recally-io/dex/internal/privatepath"
)

// legacyKey names an old flat file: the Bot whose directory held it, and its file name.
type legacyKey struct{ botID, name string }

// legacyIndex maps each upgraded old file to the Artifact that holds it as version 1.
func (s *Service) legacyIndex() (map[legacyKey]string, error) {
	files, err := fs.Glob(s.root.FS(), "*/artifact.json")
	if err != nil {
		return nil, err
	}
	index := map[legacyKey]string{}
	for _, name := range files {
		id := path.Dir(name)
		var rec record
		if checkID(id) != nil || readJSON(s.root, name, &rec) != nil || rec.LegacyName == "" {
			continue
		}
		if v, err := readVersion(s.root, id, 1); err == nil {
			index[legacyKey{v.BotID, rec.LegacyName}] = id
		}
	}
	return index, nil
}

// Start opens the store, removes unfinished staging, and upgrades the old per-Bot directories
// <data dir>/agents/<bot>/artifacts. Each old file becomes an Artifact with version 1, keyed by
// the Bot and the file name, and is removed after the Artifact is committed. A stop at any step
// leaves each file in the old place or in a complete Artifact, and the next start finishes the
// work. Any error stops the start and keeps the old files.
func (s *Service) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.root == nil {
		dir := filepath.Join(s.dataDir, dirName)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return err
		}
		s.root = root
	}
	if err := s.root.RemoveAll(stagingName); err != nil {
		return err
	}
	bots, err := os.ReadDir(filepath.Join(s.dataDir, "agents"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	index, err := s.legacyIndex()
	if err != nil {
		return err
	}
	for _, b := range bots {
		if b.IsDir() {
			if err := s.upgradeBot(b.Name(), index); err != nil {
				return errors.Join(errors.New("upgrade artifacts of bot "+b.Name()), err)
			}
		}
	}
	return nil
}

// UpgradeBot preserves the flat Artifacts of one Bot before offline purge. It does not sweep
// staging files or look at any other Bot.
func (s *Service) UpgradeBot(botID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	workspace, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = workspace.Close() }()
	if err := privatepath.CheckDir(workspace, "agents", botID, "artifacts"); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := privatepath.CheckDir(workspace, dirName); errors.Is(err, fs.ErrNotExist) {
		if err := workspace.Mkdir(dirName, 0700); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	root, err := workspace.OpenRoot(dirName)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if s.root != nil {
		return errors.New("offline Artifact upgrade requires a closed store")
	}
	s.root = root
	defer func() { s.root = nil }()
	index, err := s.legacyIndex()
	if err != nil {
		return err
	}
	old, err := workspace.OpenRoot(filepath.Join("agents", botID, "artifacts"))
	if err != nil {
		return err
	}
	defer func() { _ = old.Close() }()
	if err := s.upgradeFrom(old, botID, index); err != nil {
		return err
	}
	entries, err := fs.ReadDir(old.FS(), ".")
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errors.New("legacy Artifact directory still contains unrecognized entries")
	}
	return nil
}

func (s *Service) upgradeBot(botID string, index map[legacyKey]string) error {
	old, err := os.OpenRoot(filepath.Join(s.dataDir, "agents", botID, "artifacts"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = old.Close() }()
	return s.upgradeFrom(old, botID, index)
}

func (s *Service) upgradeFrom(old *os.Root, botID string, index map[legacyKey]string) error {
	entries, err := fs.ReadDir(old.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || checkName(name) != nil {
			continue
		}
		key := legacyKey{botID, name}
		if _, done := index[key]; !done {
			id, err := s.upgradeFile(old, botID, name)
			if err != nil {
				return err
			}
			index[key] = id
		}
		// The Artifact is committed, so the old file is a copy.
		if err := old.Remove(name); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) upgradeFile(old *os.Root, botID, name string) (string, error) {
	f, err := openRegular(old, name)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	stat, err := f.Stat()
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	id := uuid.NewV7().String()
	v := Version{
		Number: 1, FileName: name, Size: int64(len(data)), MimeType: mimeOf(name, data), BotID: botID,
		CreatedAt: stat.ModTime().UTC(),
	}
	return id, s.commit(id, record{Name: name, LegacyName: name}, v, data)
}
