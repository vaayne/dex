package antigravity

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/vaayne/dex/oar/cli"
)

const (
	minVersion            = "1.5.0"
	disableAutoUpdateEnv  = "AGY_CLI_DISABLE_AUTO_UPDATE"
	stateHomeEnv          = "GEMINI_HOME"
	executableOverrideEnv = "OAR_ANTIGRAVITY_BIN"
)

var (
	versionPattern = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)
	helpIdentity   = regexp.MustCompile(`(?s)\bUsage of\b.*(?:--conversation|--print-timeout|--remote-agent|\bantigravity-cli\b|Start the Agent Client Protocol \(ACP\) stdio server)`)
)

// envValue reads the env slice with Windows' case-insensitive key lookup.
func envValue(env []string, key string) (string, bool) {
	if runtime.GOOS != "windows" {
		return cli.EnvValue(env, key)
	}
	for _, entry := range slices.Backward(env) {
		name, value, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(name, key) {
			return value, true
		}
	}
	return "", false
}

func withEnv(env []string, key, value string) []string {
	out := slices.Clone(env)
	for i := range out {
		name, _, ok := strings.Cut(out[i], "=")
		if ok && (name == key || runtime.GOOS == "windows" && strings.EqualFold(name, key)) {
			out[i] = key + "=" + value
			return out
		}
	}
	return append(out, key+"="+value)
}

// antigravityEnvironment adds the default auto-updater suppression unless the
// caller already named the variable.
func antigravityEnvironment(env []string) []string {
	if _, ok := envValue(env, disableAutoUpdateEnv); ok {
		return slices.Clone(env)
	}
	return withEnv(env, disableAutoUpdateEnv, "true")
}

func environmentHome(env []string) string {
	if home, ok := envValue(env, "HOME"); ok && home != "" && runtime.GOOS != "windows" {
		return home
	}
	if home, ok := envValue(env, "USERPROFILE"); ok && home != "" {
		return home
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return ""
}

func antigravityStateArgs(env []string) []string {
	dir, ok := envValue(env, stateHomeEnv)
	if !ok || dir == "" {
		return nil
	}
	return []string{"--gemini-dir", dir}
}

func antigravityUsesDefaultState(env []string) bool {
	dir, ok := envValue(env, stateHomeEnv)
	if !ok || dir == "" {
		return true
	}
	home := environmentHome(env)
	if home == "" {
		return false
	}
	requested, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	native, err := filepath.Abs(filepath.Join(home, ".gemini"))
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(requested, native)
	}
	return requested == native
}

func defaultStateQueryUnavailable() string {
	return "agy models cannot select GEMINI_HOME; isolate HOME (USERPROFILE on Windows) for authentication and usage queries"
}

func locateExecutable(entry string, env []string) string {
	if strings.ContainsAny(entry, `/\`) {
		if isExecutableFile(entry) {
			return entry
		}
		return ""
	}
	for _, name := range []string{entry, entry + ".exe"} {
		if path, err := cli.LookupExecutable(name, env); err == nil {
			return path
		}
	}
	return ""
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Mode().IsRegular() && info.Mode()&0o111 != 0
}

func readAntigravityVersion(out string) string {
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return ""
	}
	version := fields[0]
	if versionPattern.MatchString(version) {
		return version
	}
	return ""
}

func isAcceptedStableVersion(version string) bool {
	match := versionPattern.FindStringSubmatch(version)
	if match == nil {
		return false
	}
	return semverAtLeast(version, minVersion)
}

func parseSemver(text string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(text, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		switch i {
		case 0:
			out[0] = n
		case 1:
			out[1] = n
		case 2:
			out[2] = n
		}
	}
	return out, true
}

func semverAtLeast(version, required string) bool {
	a, okA := parseSemver(version)
	b, okB := parseSemver(required)
	if !okA || !okB {
		return false
	}
	for i := range 3 {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return true
}

func trimErrorDetail(text string) string {
	text = sanitizeSingleLine(text)
	const limit = 240
	if len(text) > limit {
		text = text[len(text)-limit:]
	}
	return text
}

func sanitizeSingleLine(text string) string {
	out := make([]rune, 0, min(len(text), 240))
	space := false
	for _, r := range text {
		if r == '\r' || r == '\n' || r == '\t' || r == ' ' {
			if len(out) > 0 {
				space = true
			}
			continue
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		if space {
			out = append(out, ' ')
			space = false
		}
		out = append(out, r)
	}
	return string(out)
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type commandResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Err      error
}

func runExecutable(ctx context.Context, path, cwd string, env []string, args ...string) commandResult {
	cmd := exec.CommandContext(ctx, path, args...) // #nosec G204 -- path is the resolved fixed runtime executable.
	if cwd != "" {
		cmd.Dir = cwd
	}
	if env != nil {
		cmd.Env = env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		result := commandResult{ExitCode: -1, Err: err}
		if ctx.Err() != nil {
			result.Err = context.Cause(ctx)
		}
		return result
	}
	stop := context.AfterFunc(ctx, func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Process.Kill()
		}
	})
	err := cmd.Wait()
	stop()
	result := commandResult{Stdout: stdout.String(), Stderr: stderr.String(), Err: err}
	if err == nil {
		if ctx.Err() != nil {
			result.ExitCode = -1
			result.Err = context.Cause(ctx)
		}
		return result
	}
	if ctx.Err() != nil {
		result.ExitCode = -1
		result.Err = context.Cause(ctx)
		return result
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		result.ExitCode = ee.ExitCode()
		result.Err = nil
		return result
	}
	if ctx.Err() != nil {
		result.ExitCode = -1
		result.Err = context.Cause(ctx)
		return result
	}
	result.ExitCode = -1
	return result
}

func sameDirectory(left, right string) bool {
	normalize := func(dir string) string {
		if runtime.GOOS == "windows" && len(dir) >= 4 && dir[0] == '/' && dir[2] == ':' && dir[3] == '/' {
			dir = dir[1:]
		}
		return dir
	}
	left, right = normalize(left), normalize(right)
	absLeft, errLeft := filepath.Abs(left)
	absRight, errRight := filepath.Abs(right)
	if errLeft == nil && errRight == nil && absLeft == absRight {
		return true
	}
	if errLeft == nil && errRight == nil {
		if realLeft, err := filepath.EvalSymlinks(absLeft); err == nil {
			if realRight, err := filepath.EvalSymlinks(absRight); err == nil {
				if runtime.GOOS == "windows" {
					return strings.EqualFold(realLeft, realRight)
				}
				return realLeft == realRight
			}
		}
	}
	return false
}
