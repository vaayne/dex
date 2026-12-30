package bot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/privatepath"
)

func RemoveBotHome(dataDir, id string) error {
	if err := db.ValidateBotID(id); err != nil {
		return err
	}
	if id == "default" || id == "coordinator" {
		return db.ErrDefaultBot
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := privatepath.CheckDir(root, "agents", id); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	path := filepath.Join("agents", id)
	if err := root.RemoveAll(path); err != nil {
		return err
	}
	return confirmMissing(root, path)
}

var legacyVaultName = regexp.MustCompile(`^(agent-[A-Za-z0-9_-]{1,64}|mcp-[a-f0-9]{64})\.age$`)

// RemoveBotLegacyVaultFiles removes only the basenames attributed by the deletion inventory.
func RemoveBotLegacyVaultFiles(dataDir string, files []string) error {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := privatepath.CheckDir(root, "vault"); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, f := range files {
		if !legacyVaultName.MatchString(f) || f == "agent-default.age" {
			return fmt.Errorf("unsafe legacy vault filename %q", f)
		}
		path := filepath.Join("vault", f)
		info, err := root.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsafe legacy vault file %q", f)
		}
		if err := root.Remove(path); err != nil {
			return err
		}
		if err := confirmMissing(root, path); err != nil {
			return err
		}
	}
	return nil
}

func confirmMissing(root *os.Root, path string) error {
	if _, err := root.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return fmt.Errorf("private data still present at %q", path)
}
