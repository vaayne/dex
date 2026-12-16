package engine

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/mod/semver"

	"github.com/MichaelKinsy/PiG/durable/env"
	"github.com/recally-io/dex/internal/acpproc"
	"github.com/recally-io/dex/internal/runner/outbound"
)

// ACPUpdate is the npm package state of the CLI of an ACP provider, on the
// Runner of the provider. Supported is false when the CLI is not an npm
// package. An ACP adapter package also contains its coding agent, so an
// update of the package updates the agent that Dex runs.
type ACPUpdate struct {
	Supported bool   `json:"supported"`
	Package   string `json:"package,omitempty"`
	Current   string `json:"current,omitempty"`
	Latest    string `json:"latest,omitempty"`
	Available bool   `json:"available"`
}

// npmInstall is where npm installed the package of a CLI executable.
type npmInstall struct {
	name, version string
	// prefix is the --prefix value. A global install uses <prefix>/lib/node_modules.
	prefix string
	global bool
}

// npmHost is the Runner of a CLI: the Dex host or a Machine. Paths are POSIX paths.
type npmHost interface {
	// program returns the real path of a command on the PATH of the Runner.
	program(ctx context.Context, command string) (string, error)
	readFile(ctx context.Context, name string) ([]byte, error)
	// npm runs npm in dir and returns its stdout. A non-empty bin comes first on PATH.
	npm(ctx context.Context, dir, bin string, args ...string) (string, error)
}

var npmPackageName = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._~-]*/)?[a-z0-9][a-z0-9._~-]*$`)

// packageRunners choose the package to run from their arguments, as npx does.
// Their own package is not the CLI, so Dex does not offer to update it.
var packageRunners = []string{"npm", "pnpm", "yarn", "bun"}

// findNpmInstall maps a resolved executable path such as
// <prefix>/lib/node_modules/@scope/name/dist/index.js to its npm package.
func findNpmInstall(ctx context.Context, host npmHost, program string) (npmInstall, bool) {
	parts := strings.Split(program, "/")
	i := len(parts) - 1
	for i >= 0 && parts[i] != "node_modules" {
		i--
	}
	n := 1
	if i >= 0 && i+1 < len(parts) && strings.HasPrefix(parts[i+1], "@") {
		n = 2
	}
	if i < 1 || i+n >= len(parts) {
		return npmInstall{}, false
	}
	raw, err := host.readFile(ctx, path.Join(strings.Join(parts[:i+1+n], "/"), "package.json"))
	if err != nil {
		return npmInstall{}, false
	}
	var pkg struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &pkg) != nil || pkg.Name != strings.Join(parts[i+1:i+1+n], "/") ||
		!npmPackageName.MatchString(pkg.Name) || slices.Contains(packageRunners, pkg.Name) || !semver.IsValid("v"+pkg.Version) {
		return npmInstall{}, false
	}
	root := strings.Join(parts[:i], "/")
	if path.Base(root) == "lib" {
		return npmInstall{name: pkg.Name, version: pkg.Version, prefix: path.Dir(root), global: true}, true
	}
	return npmInstall{name: pkg.Name, version: pkg.Version, prefix: root}, true
}

// acpNpmInstall finds the Runner and npm package of a saved ACP provider.
func (c *Catalog) acpNpmInstall(ctx context.Context, providerID string) (npmHost, npmInstall, bool, error) {
	c.mu.Lock()
	r := c.custom[providerID]
	c.mu.Unlock()
	if r != nil && r.settings.API == "oar" {
		return nil, npmInstall{}, false, nil
	}
	if r == nil || r.settings.API != "acp" {
		return nil, npmInstall{}, false, ErrNoAcpProvider
	}
	var host npmHost = localNpm{c}
	if r.settings.remoteACP() {
		launcher, err := c.remoteAcpLauncher(ctx, r.settings.RunnerID)
		if err != nil {
			return nil, npmInstall{}, false, err
		}
		host = remoteNpm{launcher.client}
	}
	// A command that the Runner cannot find is not an npm package that Dex can update.
	program, err := host.program(ctx, r.settings.Command)
	install, ok := npmInstall{}, false
	if err == nil {
		install, ok = findNpmInstall(ctx, host, program)
	}
	return host, install, ok, nil
}

// npmBin is the bin directory of a global prefix, so that its npm and node run.
func (i npmInstall) npmBin() string {
	if i.global {
		return path.Join(i.prefix, "bin")
	}
	return ""
}

// ACPUpdateStatus compares the installed npm package of an ACP provider with
// the latest version that npm reports on the same Runner.
func (c *Catalog) ACPUpdateStatus(ctx context.Context, providerID string) (ACPUpdate, error) {
	host, install, ok, err := c.acpNpmInstall(ctx, providerID)
	if err != nil || !ok {
		return ACPUpdate{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := host.npm(ctx, install.prefix, install.npmBin(), "view", install.name+"@latest", "version")
	if err != nil {
		return ACPUpdate{}, err
	}
	latest := strings.TrimSpace(out[strings.LastIndexByte(strings.TrimSpace(out), '\n')+1:])
	if !semver.IsValid("v" + latest) {
		return ACPUpdate{}, &privateError{message: "npm did not report a version for " + install.name + "."}
	}
	return ACPUpdate{
		Supported: true, Package: install.name, Current: install.version, Latest: latest,
		Available: semver.Compare("v"+latest, "v"+install.version) > 0,
	}, nil
}

// UpdateACP installs the latest npm version of the package of an ACP provider
// in its current location on its Runner. One update runs at a time. The next
// configuration lists the models of the provider again.
func (c *Catalog) UpdateACP(ctx context.Context, providerID string) error {
	c.updateMu.Lock()
	defer c.updateMu.Unlock()
	host, install, ok, err := c.acpNpmInstall(ctx, providerID)
	if err != nil {
		return err
	}
	if !ok {
		return &privateError{message: "This CLI is not an npm package on its Runner. Update it in the way that you installed it."}
	}
	args := []string{"install", "--prefix", install.prefix, "--no-fund", "--no-audit", install.name + "@latest"}
	if install.global {
		args = append(args, "--global")
	}
	// A killed npm install can leave a partial package, so a closed request does not stop it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	if _, err = host.npm(ctx, install.prefix, install.npmBin(), args...); err != nil {
		return err
	}
	c.mu.Lock()
	if r := c.custom[providerID]; r != nil {
		r.stale = true
	}
	c.mu.Unlock()
	return nil
}

func npmFailure(ctx context.Context, command, stderr string, err error) error {
	if ctx.Err() != nil {
		return &privateError{message: "npm " + command + " timed out.", cause: errors.Join(ctx.Err(), err)}
	}
	detail := strings.TrimSpace(stderr)
	if len(detail) > acpErrorDetailLimit {
		detail = detail[len(detail)-acpErrorDetailLimit:]
	}
	return &privateError{message: "npm " + command + " failed: " + acpSanitizeError(detail), cause: err}
}

// localNpm is the Dex host. It uses the same PATH as a local ACP CLI.
type localNpm struct{ c *Catalog }

func (h localNpm) program(ctx context.Context, command string) (string, error) {
	program, err := acpproc.FindProgram(command, h.c.localAcpPath(ctx))
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(program)
}

func (localNpm) readFile(_ context.Context, name string) ([]byte, error) {
	return os.ReadFile(name) //nolint:gosec // name is a package.json beside the resolved CLI.
}

func (h localNpm) npm(ctx context.Context, dir, bin string, args ...string) (string, error) {
	dirs := h.c.localAcpPath(ctx)
	if bin != "" {
		dirs = append([]string{bin}, dirs...)
	}
	program, env, err := acpproc.ResolveProgram("npm", dirs, os.LookupEnv)
	if err != nil {
		return "", &privateError{message: "npm is not on the Dex host PATH.", cause: err}
	}
	cmd := exec.CommandContext(ctx, program, args...) //nolint:gosec // The arguments are fixed, and the package name is validated.
	cmd.Dir, cmd.Env = dir, env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// npm starts install scripts. Stop the whole group on timeout.
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", npmFailure(ctx, args[0], stderr.String(), err)
	}
	return stdout.String(), nil
}

// remoteNpm is a Machine. Its commands use the login PATH of dex-agent, which
// is also the PATH that starts the ACP CLI there.
type remoteNpm struct{ client *outbound.Client }

// exec runs argv on the Machine and returns its stdout and stderr. A non-zero exit is an error.
func (h remoteNpm) exec(ctx context.Context, dir string, argv ...string) (string, string, error) {
	var stdout, stderr strings.Builder
	code, err := h.client.Exec(ctx, argv, outbound.ExecParams{Cwd: dir}, func(text string, stream env.ShellStream) {
		if stream == env.ShellStderr {
			stderr.WriteString(text)
		} else {
			stdout.WriteString(text)
		}
	})
	if err == nil && code != 0 {
		err = fmt.Errorf("exit status %d", code)
	}
	return stdout.String(), stderr.String(), err
}

func (h remoteNpm) program(ctx context.Context, command string) (string, error) {
	out, _, err := h.exec(ctx, "", "/bin/sh", "-c", `command -v -- "$1"`, "sh", command)
	if err != nil {
		return "", err
	}
	var canonical outbound.PathResult
	if err := h.client.Call(ctx, outbound.MethodCanonical, &outbound.PathParams{Path: strings.TrimSpace(out)}, &canonical); err != nil {
		return "", err
	}
	return canonical.Path, nil
}

func (h remoteNpm) readFile(ctx context.Context, name string) ([]byte, error) {
	var text outbound.TextResult
	err := h.client.Call(ctx, outbound.MethodText, &outbound.PathParams{Path: name}, &text)
	return []byte(text.Text), err
}

func (h remoteNpm) npm(ctx context.Context, dir, bin string, args ...string) (string, error) {
	// $0 is bin. sh -c keeps the PATH of the Machine and adds bin in front of it.
	argv := append([]string{"/bin/sh", "-c", `[ -n "$0" ] && PATH="$0:$PATH"; exec npm "$@"`, bin}, args...)
	stdout, stderr, err := h.exec(ctx, dir, argv...)
	if err != nil {
		if errors.Is(err, outbound.ErrOffline) || errors.Is(err, outbound.ErrUnknown) {
			return "", &privateError{message: acpRunnerOffline, cause: err}
		}
		return "", npmFailure(ctx, args[0], stderr, err)
	}
	return stdout, nil
}
