package dexoar

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/cliproc"
)

// MinNodeMajor is the minimum supported Node.js major version required by @botiverse/oar.
const MinNodeMajor = 24

// ErrNodeNotFound reports that no Node.js executable could be located.
var ErrNodeNotFound = errors.New("node executable not found")

// ErrNodeUnsupported reports that the located Node.js version is older than MinNodeMajor.
var ErrNodeUnsupported = fmt.Errorf("node version %d or newer is required", MinNodeMajor)

// ErrClosed reports that the dex-oar client or supervisor has been closed.
var ErrClosed = errors.New("dex-oar client is closed")

// ParseNodeMajor parses the major version integer from a `node --version` string (e.g. "v24.14.1").
func ParseNodeMajor(version string) (int, error) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(version), "v")
	majorText, _, _ := strings.Cut(trimmed, ".")
	if majorText == "" {
		return 0, fmt.Errorf("invalid node version %q", version)
	}
	major, err := strconv.Atoi(majorText)
	if err != nil || major <= 0 {
		return 0, fmt.Errorf("invalid node version %q", version)
	}
	return major, nil
}

// ResolveNode locates a Node.js binary and verifies that its version is at least MinNodeMajor.
func ResolveNode(ctx context.Context, nodePath string, dirs []string) (program, version string, err error) {
	switch {
	case nodePath != "":
		program, err = exec.LookPath(nodePath)
	case len(dirs) > 0:
		program, err = cliproc.FindProgram("node", dirs)
	default:
		program, err = exec.LookPath("node")
	}
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", "", ErrNodeNotFound
		}
		return "", "", fmt.Errorf("locate node: %w", err)
	}

	vctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(vctx, program, "--version") //nolint:gosec // Program comes from explicit override or PATH lookup.
	out, err := cmd.Output()
	if err != nil {
		return "", "", fmt.Errorf("check node version for %s: %w", program, err)
	}
	version = strings.TrimSpace(string(out))
	major, err := ParseNodeMajor(version)
	if err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrNodeUnsupported, err)
	}
	if major < MinNodeMajor {
		return "", "", fmt.Errorf("%w: found %s", ErrNodeUnsupported, version)
	}
	return program, version, nil
}

// DefaultEnv builds the minimal environment passed to the dex-oar daemon.
func DefaultEnv(dirs []string, home string) []string {
	envList := []string{"PATH=" + strings.Join(dirs, string(os.PathListSeparator))}
	for _, key := range []string{"HOME", "TMPDIR", "USER", "LOGNAME", "LANG"} {
		var value string
		var ok bool
		if key == "HOME" && home != "" {
			value, ok = home, true
		} else {
			value, ok = os.LookupEnv(key)
		}
		if ok {
			envList = append(envList, key+"="+value)
		}
	}
	return envList
}
