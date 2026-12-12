// Package privatepath confines Bot cleanup to non-symlink workspace paths.
package privatepath

import (
	"fmt"
	"os"
	"path/filepath"
)

// CheckDir verifies each ancestor of a fixed relative directory. Missing paths return an error
// matching os.ErrNotExist. The caller keeps the workspace lock during multi-step cleanup.
func CheckDir(root *os.Root, segments ...string) error {
	var path string
	for _, segment := range segments {
		if !filepath.IsLocal(segment) || filepath.Base(segment) != segment || segment == "." {
			return fmt.Errorf("unsafe private directory segment %q", segment)
		}
		path = filepath.Join(path, segment)
		info, err := root.Lstat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("unsafe private directory %q: not a real directory", path)
		}
	}
	return nil
}
