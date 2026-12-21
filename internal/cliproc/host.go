// Package cliproc manages host identity, CLI executable resolution, and the CLI MCP bridge.
package cliproc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// HostKey keeps the same inputs and order as the saved CLI bindings.
func HostKey(home string) (string, error) {
	id := machineID()
	home, err := filepath.EvalSymlinks(home)
	if id == "" || err != nil || !filepath.IsAbs(home) {
		return "", errors.Join(errors.New("cannot identify this local CLI host and home"), err)
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{runtime.GOOS, id, strconv.Itoa(os.Getuid()), home}, "\x00")))
	return hex.EncodeToString(sum[:]), nil
}

// A canceled caller cannot affect the cached machine ID.
var machineID = sync.OnceValue(func() string {
	switch runtime.GOOS {
	case "linux":
		if raw, err := os.ReadFile("/etc/machine-id"); err == nil {
			return strings.TrimSpace(string(raw))
		}
	case "darwin":
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice")
		cmd.Env = []string{}
		if raw, err := cmd.Output(); err == nil {
			for line := range strings.SplitSeq(string(raw), "\n") {
				if key, value, ok := strings.Cut(strings.TrimSpace(line), " = "); ok && key == `"IOPlatformUUID"` {
					return strings.Trim(value, `"`)
				}
			}
		}
	}
	return ""
})

// ResolveProgram finds the executable and builds the environment for its process.
// dirs must come from ExecutablePath. lookup supplies the host-specific values.
func ResolveProgram(command string, dirs []string, lookup func(string) (string, bool)) (string, []string, error) {
	program, err := FindProgram(command, dirs)
	if err != nil {
		return "", nil, err
	}
	return program, Environment(dirs, lookup), nil
}

// Environment is the filtered process environment for a resolved CLI host.
func Environment(dirs []string, lookup func(string) (string, bool)) []string {
	env := []string{"PATH=" + strings.Join(dirs, string(os.PathListSeparator))}
	for _, key := range []string{"HOME", "TMPDIR", "USER", "LOGNAME", "LANG", "GEMINI_HOME", "OAR_ANTIGRAVITY_BIN", "AGY_CLI_DISABLE_AUTO_UPDATE"} {
		if value, ok := lookup(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func ExecutablePath(path, cwd string) []string {
	var dirs []string
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		dir = filepath.Clean(dir)
		if cwd != "" {
			if resolved, _ := filepath.EvalSymlinks(dir); dir == cwd || resolved == cwd {
				continue
			}
		}
		dirs = append(dirs, dir)
	}
	return dirs
}

func FindProgram(command string, dirs []string) (string, error) {
	if filepath.IsAbs(command) {
		return exec.LookPath(command)
	}
	if command != "" && !strings.ContainsRune(command, filepath.Separator) {
		for _, dir := range dirs {
			if program, err := exec.LookPath(filepath.Join(dir, command)); err == nil {
				return program, nil
			}
		}
	}
	return "", exec.ErrNotFound
}
