package runner

import (
	"context"
	"crypto/sha256"
	_ "embed" // Embed the single-source stdlib-only SSH helper for offline -trimpath builds.
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

//go:embed sshenv/sshenv.go
var sshEnvServerSource []byte

const sshEnvGoMod = "module dex-ssh-env\n\ngo 1.26\n"

const sshEnvMainWrapper = `package main

import (
	"log"

	"dex-ssh-env/sshenv"
)

func main() {
	if err := sshenv.RunMain(); err != nil {
		log.Fatal(err)
	}
}
`

func sshEnvSourceVersion() string {
	sum := sha256.Sum256(sshEnvServerSource)
	return hex.EncodeToString(sum[:6])
}

func buildPiEnvDaemon(ctx context.Context, goBin, goos, goarch, outPath string) error {
	absOutPath, err := filepath.Abs(outPath)
	if err != nil {
		return err
	}
	srcDir, err := os.MkdirTemp("", "dex-ssh-env-src-*")
	if err != nil {
		return fmt.Errorf("create dex-ssh-env build dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(srcDir) }()

	pkgDir := filepath.Join(srcDir, "sshenv")
	if err := os.MkdirAll(pkgDir, 0o700); err != nil {
		return fmt.Errorf("create dex-ssh-env package dir: %w", err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "go.mod"), []byte(sshEnvGoMod), 0o600); err != nil {
		return fmt.Errorf("write dex-ssh-env go.mod: %w", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "sshenv.go"), sshEnvServerSource, 0o600); err != nil {
		return fmt.Errorf("write dex-ssh-env sshenv.go: %w", err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "main.go"), []byte(sshEnvMainWrapper), 0o600); err != nil {
		return fmt.Errorf("write dex-ssh-env main.go: %w", err)
	}

	cmd := exec.CommandContext(ctx, goBin, "build", "-trimpath", "-ldflags=-s -w", "-o", absOutPath, ".") //nolint:gosec // builds embedded stdlib-only dex-ssh-env helper binary
	cmd.Dir = srcDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "GOOS="+goos, "GOARCH="+goarch)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("build pi-env daemon (%s/%s): %w: %s", goos, goarch, err, strings.TrimSpace(string(out)))
	}
	return nil
}
