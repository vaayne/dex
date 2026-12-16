package cliproc

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

//go:embed oar.mjs.gz
var oarBundle []byte

var ErrOARNode = errors.New("bundled OAR requires Node.js 24 or later on the CLI host PATH")

func bundledOARNode(ctx context.Context, dirs, env []string) (string, error) {
	node, err := FindProgram("node", dirs)
	if err != nil {
		return "", errors.Join(ErrOARNode, err)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "--version") //nolint:gosec // Use the same host PATH as the CLI.
	cmd.Env = env
	cmd.WaitDelay = time.Second
	version, err := cmd.Output()
	if err != nil {
		return "", errors.Join(ErrOARNode, err)
	}
	majorText, _, found := strings.Cut(strings.TrimPrefix(strings.TrimSpace(string(version)), "v"), ".")
	major, err := strconv.Atoi(majorText)
	if !found || err != nil || major < 24 {
		return "", ErrOARNode
	}
	return node, nil
}

func unpackOAR() (string, error) {
	bundle, err := gzip.NewReader(bytes.NewReader(oarBundle))
	if err != nil {
		return "", fmt.Errorf("open bundled OAR: %w", err)
	}
	defer bundle.Close()
	file, err := os.CreateTemp("", "dex-oar-*.mjs")
	if err != nil {
		return "", fmt.Errorf("create bundled OAR script: %w", err)
	}
	_, copyErr := io.Copy(file, bundle) //nolint:gosec // The input is embedded at build time.
	if err := errors.Join(copyErr, file.Close()); err != nil {
		_ = os.Remove(file.Name())
		return "", fmt.Errorf("write bundled OAR script: %w", err)
	}
	return file.Name(), nil
}
