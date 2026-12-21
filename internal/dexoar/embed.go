// Package dexoar embeds, extracts, supervises, and speaks JSON-RPC 2.0 to the
// dex-oar TypeScript sidecar daemon.
package dexoar

import (
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

//go:embed dist/dex-oar.mjs.gz
var bundleGZ []byte

// maxBundleBytes bounds decompressed bundle size to guard against corrupt or oversized archives.
const maxBundleBytes = 32 << 20

var bundleDigest = sync.OnceValue(func() string {
	sum := sha256.Sum256(bundleGZ)
	return hex.EncodeToString(sum[:])
})

// BundleDigest returns the hex-encoded SHA-256 digest of the embedded gzipped bundle.
func BundleDigest() string {
	return bundleDigest()
}

// Extract writes the embedded dex-oar.mjs bundle into cacheDir (or a temp directory
// when empty) under a digest-named file and returns its path. Repeated calls reuse
// an existing non-empty file with the matching digest.
func Extract(cacheDir string) (string, error) {
	if cacheDir == "" {
		cacheDir = filepath.Join(os.TempDir(), "dex-oar")
	}
	target := filepath.Join(cacheDir, "dex-oar-"+BundleDigest()[:16]+".mjs")
	if info, err := os.Stat(target); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		return target, nil
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return "", fmt.Errorf("create dex-oar cache dir: %w", err)
	}
	tmp, err := os.CreateTemp(cacheDir, "dex-oar-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create dex-oar temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("chmod dex-oar temp file: %w", err)
	}
	gz, err := gzip.NewReader(newBytesReader(bundleGZ))
	if err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("open embedded dex-oar bundle: %w", err)
	}
	n, copyErr := io.Copy(tmp, io.LimitReader(gz, maxBundleBytes))
	gzCloseErr := gz.Close()
	fileCloseErr := tmp.Close()
	if err := errors.Join(copyErr, gzCloseErr, fileCloseErr); err != nil {
		return "", fmt.Errorf("extract dex-oar bundle: %w", err)
	}
	if n == 0 || n >= maxBundleBytes {
		return "", fmt.Errorf("embedded dex-oar bundle size out of range: %d bytes", n)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return "", fmt.Errorf("install dex-oar bundle: %w", err)
	}
	cleanup = false
	return target, nil
}

type bytesReader struct {
	data []byte
	pos  int
}

func newBytesReader(data []byte) *bytesReader { return &bytesReader{data: data} }

func (r *bytesReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	return n, nil
}
