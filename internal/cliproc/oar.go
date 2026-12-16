package cliproc

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"

	"github.com/recally-io/dex/internal/cliproc/oarbin"
)

var oarBundleHash = sync.OnceValue(func() string {
	return fmt.Sprintf("%x", sha256.Sum256(oarbin.Bundle))
})

func bundledOAR(ctx context.Context) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("find bundled OAR cache: %w", err)
	}
	dir := filepath.Join(cache, "dex-oar")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create bundled OAR cache: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", fmt.Errorf("inspect bundled OAR cache: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || info.Mode().Perm() != 0o700 || !ok || int(stat.Uid) != os.Geteuid() {
		return "", errors.New("bundled OAR cache must be a private directory owned by the current user")
	}

	path := filepath.Join(dir, "oar-"+oarBundleHash())
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm() == 0o700 {
		return path, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect bundled OAR executable: %w", err)
	}

	bundle, err := gzip.NewReader(bytes.NewReader(oarbin.Bundle))
	if err != nil {
		return "", fmt.Errorf("open bundled OAR: %w", err)
	}
	defer bundle.Close()
	file, err := os.CreateTemp(dir, ".oar-*")
	if err != nil {
		return "", fmt.Errorf("create bundled OAR executable: %w", err)
	}
	defer os.Remove(file.Name())
	_, copyErr := io.Copy(file, bundle) //nolint:gosec // The input is embedded at build time.
	if err := errors.Join(copyErr, file.Chmod(0o700), file.Close()); err != nil {
		return "", fmt.Errorf("write bundled OAR executable: %w", err)
	}
	if runtime.GOOS == "darwin" && runtime.GOARCH == "amd64" {
		// Bun compilation invalidates the Intel binary's original signature.
		cmd := exec.CommandContext(ctx, "/usr/bin/codesign", "--force", "--sign", "-", file.Name()) //nolint:gosec // The path is from CreateTemp in the private cache.
		if output, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("sign bundled OAR executable: %w: %s", err, strings.TrimSpace(string(output)))
		}
	}
	// Publish only after close. Concurrent launches can publish identical
	// copies without changing the executable that an active process uses.
	if err := os.Rename(file.Name(), path); err != nil {
		return "", fmt.Errorf("publish bundled OAR executable: %w", err)
	}
	return path, nil
}
