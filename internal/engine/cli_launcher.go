package engine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/durable/env"
	"github.com/recally-io/dex/internal/cliproc"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/runner/outbound"
)

const (
	CLIPreviousProcess = "The previous CLI process has not exited. Check the project and the original process before sending a new message."
	cliRunnerOffline   = "Runner is offline"
)

type cliProcess struct {
	stderr   func() string
	exitCode func() int
	stdout   io.Reader
	pgid     int
	stop     func(graceful bool) bool
}

type cliLauncher interface {
	start(context.Context, CLIBinding, []string) (cliProcess, error)
}

type localCLILauncher struct {
	program string
	env     []string
	probe   bool
}

func (l localCLILauncher) start(ctx context.Context, binding CLIBinding, args []string) (cliProcess, error) {
	p, err := cliproc.Start(ctx, cliproc.Spec{
		Program: l.program, Args: args, Cwd: binding.Cwd, Env: l.env, NewSession: l.probe,
		GracefulTerm: true, CaptureStderr: true,
	})
	if err != nil {
		return cliProcess{}, err
	}
	return cliProcess{stdout: p.Stdout, pgid: p.Pgid, stop: p.Stop, stderr: p.Stderr, exitCode: p.ExitCode}, nil
}

func (a *Bots) localCLILauncher(binding CLIBinding) (localCLILauncher, error) {
	program, env, err := cliproc.ResolveProgram(binding.Command, a.Catalog.cliPath(binding.Cwd), func(key string) (string, bool) {
		if key == "HOME" {
			return a.config.Home, true
		}
		value := a.config.BaseEnv[key]
		return value, value != ""
	})
	if err != nil {
		return localCLILauncher{}, err
	}
	return localCLILauncher{program: program, env: env}, nil
}

// PinCLIWorkspace prepares and pins the bot's workspace for a local CLI session.
func (a *Bots) PinCLIWorkspace(ctx context.Context, botID string) (CLIBinding, error) {
	return a.pinLocalCLIDir(ctx, botID, "workspace")
}

func (a *Bots) pinLocalCLIDir(ctx context.Context, botID, dir string) (CLIBinding, error) {
	cwd, err := filepath.Abs(filepath.Join(a.config.DataDir, "agents", botID, dir))
	if err != nil {
		return CLIBinding{}, err
	}
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		return CLIBinding{}, err
	}
	return a.PinCLI(ctx, cwd)
}

// PinCLI identifies the host and canonical project path for a local CLI session.
func (a *Bots) PinCLI(ctx context.Context, cwd string) (CLIBinding, error) {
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

type remoteCLILauncher struct {
	client  *outbound.Client
	runners *runner.Runners
	id      string
}

func (l *remoteCLILauncher) updateError(ctx context.Context) error {
	name, err := l.runners.Name(ctx, l.id)
	return &privateError{message: fmt.Sprintf("Update dex-agent on %s to use CLI", cmp.Or(name, l.id)), cause: err}
}

func (c *Catalog) remoteCLILauncher(ctx context.Context, id string) (*remoteCLILauncher, error) {
	if c.cliRunners == nil {
		return nil, &privateError{message: cliRunnerOffline}
	}
	connect := c.cliRunners.Connection
	if ctx.Value(startupDiscoveryKey{}) == true {
		connect = c.cliRunners.WaitConnection
	}
	client, err := connect(ctx, id)
	if err != nil {
		return nil, &privateError{message: cliRunnerOffline, cause: err}
	}
	launcher := &remoteCLILauncher{client: client, runners: c.cliRunners, id: id}
	info := client.Info()
	if !info.HasCapability(outbound.MethodSpawn) || !info.HasCapability(outbound.CapabilitySpawnArgs) {
		return nil, launcher.updateError(ctx)
	}
	if info.CLIHostKey == "" {
		return nil, &privateError{message: "The Runner cannot identify its CLI host"}
	}
	return launcher, nil
}

// CLIProcessGone checks a recorded process on its original host. Failure to reach or
// identify that host does not prove that the group exited.
func (a *Bots) CLIProcessGone(ctx context.Context, runnerID, hostKey string, group int) bool {
	if runnerID == runner.LocalID {
		key, err := cliproc.HostKey(a.config.Home)
		return err == nil && key == hostKey && !cliproc.GroupExists(group)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	launcher, err := a.Catalog.remoteCLILauncher(ctx, runnerID)
	if err != nil || launcher.client.Info().CLIHostKey != hostKey {
		return false
	}
	var result outbound.CLIGroupResult
	err = launcher.client.Call(ctx, outbound.MethodCLIGroupExists, &outbound.CLIGroupParams{Group: group}, &result)
	return err == nil && !result.Exists
}

// CLIWorkdir identifies the project when the CLI runs on a different Runner.
type CLIWorkdir struct {
	RunnerID, Path string
}

func (a *Bots) CLIWorkdir(ctx context.Context, botID, runnerID, cwd string) (CLIWorkdir, error) {
	envs := a.environments(botID)
	if envs == nil {
		return CLIWorkdir{}, ErrClosed
	}
	if envs.status(ctx, runnerID) == "offline" {
		return CLIWorkdir{}, &privateError{message: cliRunnerOffline, cause: outbound.ErrOffline}
	}
	if cwd == "" {
		target, err := envs.byID(ctx, runnerID)
		if err != nil {
			return CLIWorkdir{}, remoteCLIPathError(err, "The bot workspace is unavailable on the Runner.")
		}
		cwd = target.Handle.Workspace()
	}
	return CLIWorkdir{RunnerID: runnerID, Path: cwd}, nil
}

// PinCLISessionDir gives each workdir a distinct CLI directory so a change forces a handoff.
func (a *Bots) PinCLISessionDir(ctx context.Context, runnerID, botID string, sessionID int64, workdir CLIWorkdir) (CLIBinding, error) {
	hash := sha256.Sum256([]byte(workdir.RunnerID + "\n" + workdir.Path))
	dir := fmt.Sprintf("%d/%x", sessionID, hash[:12])
	var pin CLIBinding
	var err error
	if runnerID == runner.LocalID {
		pin, err = a.pinLocalCLIDir(ctx, botID, filepath.Join("cli-sessions", dir))
	} else {
		pin, err = a.pinMachineCLIDir(ctx, runnerID, botID, "", dir)
	}
	pin.Workdir = workdir
	return pin, err
}

// PinCLITurn resolves the host and directory and keeps the verified connection for launch.
func (a *Bots) PinCLITurn(ctx context.Context, runnerID, botID, cwd string) (CLIBinding, error) {
	if runnerID == runner.LocalID {
		if cwd == "" {
			return a.PinCLIWorkspace(ctx, botID)
		}
		return a.PinCLI(ctx, cwd)
	}
	return a.pinMachineCLIDir(ctx, runnerID, botID, cwd, "")
}

func (a *Bots) pinMachineCLIDir(ctx context.Context, runnerID, botID, cwd, sessionDir string) (CLIBinding, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	launcher, err := a.Catalog.remoteCLILauncher(ctx, runnerID)
	if err != nil {
		return CLIBinding{}, err
	}
	if sessionDir != "" {
		cwd = path.Join(path.Dir(launcher.client.Info().Workspace), "cli-sessions", botID, sessionDir)
		if err := launcher.client.Call(ctx, outbound.MethodMakeDir, &outbound.MakeDirParams{Path: cwd, Recursive: new(true)}, nil); err != nil {
			return CLIBinding{}, remoteCLIPathError(err, "The CLI session directory is unavailable on the Runner.")
		}
	} else if cwd == "" {
		cwd, err = runner.PrepareMachineBotWorkspace(ctx, launcher.client, botID)
		if err != nil {
			return CLIBinding{}, remoteCLIPathError(err, "The bot workspace is unavailable on the Runner.")
		}
	}
	cwd, err = launcher.directory(ctx, cwd)
	if err != nil {
		return CLIBinding{}, remoteCLIPathError(err, "The CLI project directory is unavailable on the Runner.")
	}
	return CLIBinding{RunnerID: runnerID, HostKey: launcher.client.Info().CLIHostKey, Cwd: cwd, remote: launcher}, nil
}

func (l *remoteCLILauncher) directory(ctx context.Context, cwd string) (string, error) {
	if !path.IsAbs(cwd) {
		return "", errors.New("an absolute project directory is required")
	}
	var canonical outbound.PathResult
	if err := l.client.Call(ctx, outbound.MethodCanonical, &outbound.PathParams{Path: cwd}, &canonical); err != nil {
		return "", err
	}
	if !path.IsAbs(canonical.Path) {
		return "", errors.New("the canonical project directory is not absolute")
	}
	var info env.FileInfo
	if err := l.client.Call(ctx, outbound.MethodStat, &outbound.PathParams{Path: canonical.Path}, &info); err != nil {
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

func (l *remoteCLILauncher) start(ctx context.Context, binding CLIBinding, args []string) (cliProcess, error) {
	if args == nil {
		args = []string{}
	}
	p, err := l.client.Spawn(ctx, outbound.SpawnParams{
		Command: binding.Command, Args: args, Cwd: binding.Cwd, BlockGroup: binding.ProcessGroup,
		GracefulTerm: true, CaptureStderr: true,
	})
	if err != nil {
		return cliProcess{}, err
	}
	var result outbound.SpawnResult
	stop := func(graceful bool) bool {
		if !graceful || ctx.Err() != nil || p.Stdin.Close() != nil {
			p.Kill()
		}
		result, err = p.Wait()
		if errors.Is(err, context.Canceled) {
			// Cancellation discards the spawn reply. Check the original connection before clearing its group.
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			var group outbound.CLIGroupResult
			return l.client.Call(clean, outbound.MethodCLIGroupExists, &outbound.CLIGroupParams{Group: p.Pgid}, &group) == nil && !group.Exists
		}
		return err == nil && ctx.Err() == nil && result.GroupGone
	}
	return cliProcess{stdout: p.Stdout, pgid: p.Pgid, stop: stop,
		stderr: func() string { return result.Stderr }, exitCode: func() int { return result.ExitCode }}, nil
}

func remoteCLIStartFailure(err error) string {
	if failure, ok := errors.AsType[*privateError](err); ok {
		return failure.Error()
	}
	if failure, ok := errors.AsType[*env.FileError](err); ok && failure.Code == outbound.CodeProcessRunning {
		return CLIPreviousProcess
	}
	return remoteCLIPathError(err, "Could not start the OAR CLI on the Runner. Check the command on the Runner.").Error()
}

func cliLoginMessage(remote bool) string {
	if remote {
		return "Log in to the CLI on the Runner."
	}
	return cliLoginRequired
}

func cliTempDir(ctx context.Context, launcher *remoteCLILauncher, prefix string) (string, func(), error) {
	if launcher == nil {
		dir, err := os.MkdirTemp("", prefix+"*")
		return dir, func() { _ = os.RemoveAll(dir) }, err
	}
	client := launcher.client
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
