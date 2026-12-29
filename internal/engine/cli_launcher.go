package engine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/internal/cliproc"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
)

const cliRunnerOffline = "Runner is offline"

func (a *Bots) pinLocalCLIDir(ctx context.Context, botID, dir string) (CLIBinding, error) {
	cwd, err := filepath.Abs(filepath.Join(a.config.DataDir, "agents", botID, dir))
	if err != nil {
		return CLIBinding{}, err
	}
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		return CLIBinding{}, err
	}
	return a.pinCLI(ctx, cwd)
}

// pinCLI identifies the host and canonical project path for a local CLI session.
func (a *Bots) pinCLI(ctx context.Context, cwd string) (CLIBinding, error) {
	if !filepath.IsAbs(cwd) {
		return CLIBinding{}, errors.Join(ErrInvalidInput, errors.New("an absolute local project directory is required"))
	}
	cwd, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return CLIBinding{}, errors.Join(ErrInvalidInput, err)
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return CLIBinding{}, errors.Join(ErrInvalidInput, errors.New("the local project directory is unavailable"), err)
	}
	if err := ctx.Err(); err != nil {
		return CLIBinding{}, err
	}
	key, err := cliproc.HostKey(a.config.Home)
	if err := ctx.Err(); err != nil {
		return CLIBinding{}, err
	}
	if err != nil {
		return CLIBinding{}, errors.Join(ErrInvalidInput, err)
	}
	return CLIBinding{HostKey: key, Cwd: cwd}, nil
}

func (c *Catalog) remoteCLILauncher(ctx context.Context, id string) (*outbound.Client, error) {
	if c.accountRemoteCLI != nil {
		client, err := c.accountRemoteCLI(ctx, id)
		if err != nil {
			if errors.Is(err, outbound.ErrOffline) || errors.Is(err, outbound.ErrUnknown) {
				return nil, &privateError{message: cliRunnerOffline, cause: err}
			}
			return nil, err
		}
		return client, nil
	}
	if c.cliRunners == nil {
		return nil, &privateError{message: cliRunnerOffline}
	}
	if err := c.cliRunners.CheckCLIHost(ctx, id); err != nil {
		return nil, err
	}
	connect := c.cliRunners.Connection
	if ctx.Value(startupDiscoveryKey{}) == true {
		connect = c.cliRunners.WaitConnection
	}
	client, err := connect(ctx, id)
	if err != nil {
		return nil, &privateError{message: cliRunnerOffline, cause: err}
	}
	info := client.Info()
	if !info.HasCapability(outbound.CapDexOAR) {
		name, _ := c.cliRunners.Name(ctx, id)
		return nil, &privateError{message: fmt.Sprintf("Update dex-agent on %s to use OAR", cmp.Or(name, id)), cause: outbound.ErrDexOARUnsupported}
	}
	if info.CLIHostKey == "" {
		return nil, &privateError{message: "The Runner cannot identify its CLI host"}
	}
	return client, nil
}

// RunnerOffline reports a disconnected Machine without opening a workspace.
// Other configuration errors belong to the normal launch checks.
func (a *Bots) RunnerOffline(ctx context.Context, botID, runnerID string) bool {
	if runnerID == runner.LocalID {
		return false
	}
	envs := a.environments(botID)
	return envs != nil && envs.status(ctx, runnerID) == "offline"
}

func (a *Bots) cliWorkdir(ctx context.Context, botID, runnerID, cwd string) (string, error) {
	envs := a.environments(botID)
	if envs == nil {
		if cwd != "" {
			return cwd, nil
		}
		if a.config.ExecEnv == nil {
			return "", ErrClosed
		}
		handle, err := a.config.ExecEnv.Open(ctx, botID, runnerID)
		if err != nil {
			return "", err
		}
		defer func() { _ = handle.Close(context.WithoutCancel(ctx)) }()
		return handle.Workspace(), nil
	}
	if envs.status(ctx, runnerID) == "offline" {
		return "", &privateError{message: cliRunnerOffline, cause: outbound.ErrOffline}
	}
	if cwd == "" {
		target, err := envs.byID(ctx, runnerID)
		if err != nil {
			return "", remoteCLIPathError(err, "The bot workspace is unavailable on the Runner.")
		}
		cwd = target.Handle.Workspace()
	}
	return cwd, nil
}

// PinCLITurn keeps the provider connection and the original workdir for this turn.
func (a *Bots) PinCLITurn(ctx context.Context, runnerID, botID string, sessionID int64, target CLITarget) (CLIBinding, error) {
	ctx = runner.WithSession(ctx, sessionID)
	if _, err := a.config.ExecEnv.Stamp(ctx, botID, target.RunnerID); err != nil {
		return CLIBinding{}, err
	}
	if runnerID != target.RunnerID {
		if _, err := a.config.ExecEnv.Stamp(ctx, botID, runnerID); err != nil {
			return CLIBinding{}, err
		}
	}
	project := CLIToolProject{RunnerID: target.RunnerID, DefaultWorkspace: target.Cwd == "", Remote: runnerID != target.RunnerID}
	var pin CLIBinding
	var err error
	cwd, dir := target.Cwd, ""
	if project.Remote {
		project.Cwd, err = a.cliWorkdir(ctx, botID, project.RunnerID, cwd)
		if err != nil {
			return CLIBinding{}, err
		}
		// A workdir change must force a handoff, even on the same CLI host.
		hash := sha256.Sum256([]byte(project.RunnerID + "\n" + project.Cwd))
		dir = fmt.Sprintf("%d/%x", sessionID, hash[:12])
	}
	switch {
	case runnerID != runner.LocalID:
		pin, err = a.pinMachineCLIDir(ctx, runnerID, botID, cwd, dir)
	case dir != "":
		pin, err = a.pinLocalCLIDir(ctx, botID, filepath.Join("cli-sessions", dir))
	case cwd == "":
		pin, err = a.pinLocalCLIDir(ctx, botID, "workspace")
	default:
		pin, err = a.pinCLI(ctx, cwd)
	}
	if err != nil && runnerID == runner.LocalID {
		return CLIBinding{}, &privateError{message: "The local CLI host or project directory is unavailable.", cause: err}
	}
	if !project.Remote {
		project.Cwd = pin.Cwd
	}
	pin.RunnerID, pin.project = runnerID, project
	return pin, err
}

func (a *Bots) pinMachineCLIDir(ctx context.Context, runnerID, botID, cwd, sessionDir string) (CLIBinding, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	client, err := a.Catalog.remoteCLILauncher(ctx, runnerID)
	if err != nil {
		return CLIBinding{}, err
	}
	if sessionDir != "" {
		cwd = path.Join(path.Dir(client.Info().Workspace), "cli-sessions", botID, sessionDir)
		if err := client.Call(ctx, outbound.MethodMakeDir, &outbound.MakeDirParams{Path: cwd, Recursive: new(true)}, nil); err != nil {
			return CLIBinding{}, remoteCLIPathError(err, "The CLI session directory is unavailable on the Runner.")
		}
	} else if cwd == "" {
		cwd, err = runner.PrepareMachineBotWorkspace(ctx, client, botID)
		if err != nil {
			return CLIBinding{}, remoteCLIPathError(err, "The bot workspace is unavailable on the Runner.")
		}
	}
	cwd, err = remoteCLIDirectory(ctx, client, cwd)
	if err != nil {
		return CLIBinding{}, remoteCLIPathError(err, "The CLI project directory is unavailable on the Runner.")
	}
	return CLIBinding{HostKey: client.Info().CLIHostKey, Cwd: cwd, remote: client}, nil
}

func remoteCLIDirectory(ctx context.Context, client *outbound.Client, cwd string) (string, error) {
	if !path.IsAbs(cwd) {
		return "", errors.New("an absolute project directory is required")
	}
	var canonical outbound.PathResult
	if err := client.Call(ctx, outbound.MethodCanonical, &outbound.PathParams{Path: cwd}, &canonical); err != nil {
		return "", err
	}
	if !path.IsAbs(canonical.Path) {
		return "", errors.New("the canonical project directory is not absolute")
	}
	var info env.FileInfo
	if err := client.Call(ctx, outbound.MethodStat, &outbound.PathParams{Path: canonical.Path}, &info); err != nil {
		return "", err
	}
	if info.Kind != env.FileKindDirectory {
		return "", errors.New("the CLI project path is not a directory")
	}
	return canonical.Path, nil
}

func remoteCLIPathError(err error, message string) error {
	if errors.Is(err, outbound.ErrOffline) || errors.Is(err, outbound.ErrUnknown) {
		message = cliRunnerOffline
	}
	return &privateError{message: message, cause: err}
}

func cliLoginMessage(remote bool) string {
	if remote {
		return "Log in to the CLI on the Runner."
	}
	return cliLoginRequired
}

func cliTempDir(ctx context.Context, client *outbound.Client, prefix string) (string, func(), error) {
	if client == nil {
		dir, err := os.MkdirTemp("", prefix+"*")
		return dir, func() { _ = os.RemoveAll(dir) }, err
	}
	var dir outbound.PathResult
	if err := client.Call(ctx, outbound.MethodTempDir, &outbound.TempDirParams{Prefix: &prefix}, &dir); err != nil {
		return "", nil, remoteCLIPathError(err, "Cannot create a temporary CLI directory on the Runner.")
	}
	if !path.IsAbs(dir.Path) || path.Clean(dir.Path) != dir.Path || !strings.HasPrefix(path.Base(dir.Path), prefix) {
		return "", nil, &privateError{message: "The Runner did not return a temporary CLI directory."}
	}
	return dir.Path, func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = client.Call(cleanup, outbound.MethodRemove, &outbound.RemoveParams{Path: dir.Path, Recursive: true, Force: true}, nil)
	}, nil
}
