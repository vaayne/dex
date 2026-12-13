package engine

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"golang.org/x/mod/semver"

	"github.com/recally-io/dex/internal/acpproc"
)

// ACPUpdate is the npm package state of the CLI of a local ACP provider.
// Supported is false when the CLI is not an npm package or runs on a Machine.
// An ACP adapter package also contains its coding agent, so an update of the
// package updates the agent that Dex runs.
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

var npmPackageName = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._~-]*/)?[a-z0-9][a-z0-9._~-]*$`)

// findNpmInstall maps a resolved executable path such as
// <prefix>/lib/node_modules/@scope/name/dist/index.js to its npm package.
func findNpmInstall(program string) (npmInstall, bool) {
	parts := strings.Split(program, string(filepath.Separator))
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
	raw, err := os.ReadFile(filepath.Join(strings.Join(parts[:i+1+n], string(filepath.Separator)), "package.json"))
	if err != nil {
		return npmInstall{}, false
	}
	var pkg struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &pkg) != nil || pkg.Name != strings.Join(parts[i+1:i+1+n], "/") ||
		!npmPackageName.MatchString(pkg.Name) || !semver.IsValid("v"+pkg.Version) {
		return npmInstall{}, false
	}
	root := strings.Join(parts[:i], string(filepath.Separator))
	if filepath.Base(root) == "lib" {
		return npmInstall{name: pkg.Name, version: pkg.Version, prefix: filepath.Dir(root), global: true}, true
	}
	return npmInstall{name: pkg.Name, version: pkg.Version, prefix: root}, true
}

// localNpmInstall finds the npm package of a saved local ACP provider.
func (c *Catalog) localNpmInstall(ctx context.Context, providerID string) (npmInstall, bool, error) {
	c.mu.Lock()
	r := c.custom[providerID]
	c.mu.Unlock()
	if r == nil || r.settings.API != "acp" {
		return npmInstall{}, false, ErrNoAcpProvider
	}
	if r.settings.remoteACP() {
		return npmInstall{}, false, nil
	}
	// A command that Dex cannot find is not an npm package that Dex can update.
	program, err := acpproc.FindProgram(r.settings.Command, c.localAcpPath(ctx))
	if err == nil {
		program, err = filepath.EvalSymlinks(program)
	}
	install, ok := findNpmInstall(program)
	return install, ok && err == nil, nil
}

// ACPUpdateStatus compares the installed npm package of a local ACP provider
// with the latest version that npm reports.
func (c *Catalog) ACPUpdateStatus(ctx context.Context, providerID string) (ACPUpdate, error) {
	install, ok, err := c.localNpmInstall(ctx, providerID)
	if err != nil || !ok {
		return ACPUpdate{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := c.runNpm(ctx, install, "view", install.name+"@latest", "version")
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

// UpdateACP installs the latest npm version of the package of a local ACP
// provider in its current location. One update runs at a time. The next
// configuration lists the models of the provider again.
func (c *Catalog) UpdateACP(ctx context.Context, providerID string) error {
	c.updateMu.Lock()
	defer c.updateMu.Unlock()
	install, ok, err := c.localNpmInstall(ctx, providerID)
	if err != nil {
		return err
	}
	if !ok {
		return &privateError{message: "This CLI is not an npm package on the Dex host. Update it in the way that you installed it."}
	}
	args := []string{"install", "--prefix", install.prefix, "--no-fund", "--no-audit", install.name + "@latest"}
	if install.global {
		args = append(args, "--global")
	}
	// A killed npm install can leave a partial package, so a closed request does not stop it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	if _, err = c.runNpm(ctx, install, args...); err != nil {
		return err
	}
	c.mu.Lock()
	if r := c.custom[providerID]; r != nil {
		r.stale = true
	}
	c.mu.Unlock()
	return nil
}

// runNpm runs npm from the Dex host PATH. For a global package, the npm and
// node of that prefix come first.
func (c *Catalog) runNpm(ctx context.Context, install npmInstall, args ...string) (string, error) {
	dirs := c.localAcpPath(ctx)
	if install.global {
		dirs = append([]string{filepath.Join(install.prefix, "bin")}, dirs...)
	}
	program, env, err := acpproc.ResolveProgram("npm", dirs, os.LookupEnv)
	if err != nil {
		return "", &privateError{message: "npm is not on the Dex host PATH.", cause: err}
	}
	cmd := exec.CommandContext(ctx, program, args...) //nolint:gosec // The arguments are fixed, and the package name is validated.
	cmd.Dir, cmd.Env = install.prefix, env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// npm starts install scripts. Stop the whole group on timeout.
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", &privateError{message: "npm " + args[0] + " timed out.", cause: errors.Join(ctx.Err(), err)}
		}
		detail := strings.TrimSpace(stderr.String())
		if len(detail) > acpErrorDetailLimit {
			detail = detail[len(detail)-acpErrorDetailLimit:]
		}
		return "", &privateError{message: "npm " + args[0] + " failed: " + acpSanitizeError(detail), cause: err}
	}
	return stdout.String(), nil
}
