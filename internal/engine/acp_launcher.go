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
	"github.com/recally-io/dex/internal/acpproc"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/runner/outbound"
)

const (
	AcpPreviousProcess = "The previous ACP process has not exited. Check the project and the original process before sending a new message."
	acpRunnerOffline   = "Runner is offline"
)

type acpProcess struct {
	stderr   func() string
	exitCode func() int
	stdin    io.WriteCloser
	stdout   io.Reader
	pgid     int
	stop     func(graceful bool) bool
}

func (b AcpBinding) argv() []string {
	if len(b.Argv) > 0 {
		return b.Argv
	}
	return strings.Fields(b.Args)
}

type acpLauncher interface {
	start(context.Context, AcpBinding) (acpProcess, error)
}

type localAcpLauncher struct {
	program string
	env     []string
	probe   bool
}

func (l localAcpLauncher) start(ctx context.Context, binding AcpBinding) (acpProcess, error) {
	p, err := acpproc.Start(ctx, acpproc.Spec{
		Program: l.program, Args: binding.argv(), Cwd: binding.Cwd, Env: l.env, NewSession: l.probe,
		GracefulTerm: binding.API == "oar", CaptureStderr: binding.API == "oar",
	})
	if err != nil {
		return acpProcess{}, err
	}
	return acpProcess{stdin: p.Stdin, stdout: p.Stdout, pgid: p.Pgid, stop: p.Stop, stderr: p.Stderr, exitCode: p.ExitCode}, nil
}

func (a *Bots) localAcpLauncher(binding AcpBinding) (localAcpLauncher, error) {
	program, env, err := acpproc.ResolveProgram(binding.Command, a.Catalog.acpPath(binding.Cwd), func(key string) (string, bool) {
		if key == "HOME" {
			return a.config.Home, true
		}
		value := a.config.BaseEnv[key]
		return value, value != ""
	})
	if err != nil {
		return localAcpLauncher{}, err
	}
	return localAcpLauncher{program: program, env: env}, nil
}

// PinAcpWorkspace prepares and pins the bot's workspace for a local CLI session.
func (a *Bots) PinAcpWorkspace(ctx context.Context, botID string) (AcpBinding, error) {
	return a.pinLocalAcpDir(ctx, botID, "workspace")
}

func (a *Bots) pinLocalAcpDir(ctx context.Context, botID, dir string) (AcpBinding, error) {
	cwd, err := filepath.Abs(filepath.Join(a.config.DataDir, "agents", botID, dir))
	if err != nil {
		return AcpBinding{}, err
	}
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		return AcpBinding{}, err
	}
	return a.PinAcp(ctx, cwd)
}

// PinAcp identifies the host and canonical project path for a local CLI session.
func (a *Bots) PinAcp(ctx context.Context, cwd string) (AcpBinding, error) {
	if !filepath.IsAbs(cwd) {
		return AcpBinding{}, errors.Join(ErrInvalidInput, errors.New("an absolute local project directory is required"))
	}
	cwd, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return AcpBinding{}, errors.Join(ErrInvalidInput, err)
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return AcpBinding{}, errors.Join(ErrInvalidInput, errors.New("the local project directory is unavailable"), err)
	}
	if err := ctx.Err(); err != nil {
		return AcpBinding{}, err
	}
	key, err := acpproc.HostKey(a.config.Home)
	if err := ctx.Err(); err != nil {
		return AcpBinding{}, err
	}
	if err != nil {
		return AcpBinding{}, errors.Join(ErrInvalidInput, err)
	}
	return AcpBinding{HostKey: key, Cwd: cwd}, nil
}

type remoteAcpLauncher struct {
	client  *outbound.Client
	runners *runner.Runners
	id      string
}

func (l *remoteAcpLauncher) updateError(ctx context.Context) error {
	name, err := l.runners.Name(ctx, l.id)
	return &privateError{message: fmt.Sprintf("Update dex-agent on %s to use ACP", cmp.Or(name, l.id)), cause: err}
}

func (c *Catalog) remoteAcpLauncher(ctx context.Context, id string) (*remoteAcpLauncher, error) {
	if c.acpRunners == nil {
		return nil, &privateError{message: acpRunnerOffline}
	}
	connect := c.acpRunners.Connection
	if ctx.Value(startupDiscoveryKey{}) == true {
		connect = c.acpRunners.WaitConnection
	}
	client, err := connect(ctx, id)
	if err != nil {
		return nil, &privateError{message: acpRunnerOffline, cause: err}
	}
	launcher := &remoteAcpLauncher{client: client, runners: c.acpRunners, id: id}
	info := client.Info()
	if !info.HasCapability(outbound.MethodSpawn) || !info.HasCapability(outbound.CapabilitySpawnArgs) {
		return nil, launcher.updateError(ctx)
	}
	if info.AcpHostKey == "" {
		return nil, &privateError{message: "The Runner cannot identify its ACP host"}
	}
	return launcher, nil
}

// AcpProcessGone checks a recorded process on its original host. Failure to reach or
// identify that host does not prove that the group exited.
func (a *Bots) AcpProcessGone(ctx context.Context, runnerID, hostKey string, group int) bool {
	if runnerID == runner.LocalID {
		key, err := acpproc.HostKey(a.config.Home)
		return err == nil && key == hostKey && !acpproc.GroupExists(group)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	launcher, err := a.Catalog.remoteAcpLauncher(ctx, runnerID)
	if err != nil || launcher.client.Info().AcpHostKey != hostKey {
		return false
	}
	var result outbound.AcpGroupResult
	err = launcher.client.Call(ctx, outbound.MethodAcpGroupExists, &outbound.AcpGroupParams{Group: group}, &result)
	return err == nil && !result.Exists
}

// AcpWorkdir identifies the project when the CLI runs on a different Runner.
type AcpWorkdir struct {
	RunnerID, Path string
}

func (a *Bots) AcpWorkdir(ctx context.Context, botID, runnerID, cwd string) (AcpWorkdir, error) {
	envs := a.environments(botID)
	if envs == nil {
		return AcpWorkdir{}, ErrClosed
	}
	if envs.status(ctx, runnerID) == "offline" {
		return AcpWorkdir{}, &privateError{message: acpRunnerOffline, cause: outbound.ErrOffline}
	}
	if cwd == "" {
		target, err := envs.byID(ctx, runnerID)
		if err != nil {
			return AcpWorkdir{}, remoteAcpPathError(err, "The bot workspace is unavailable on the Runner.")
		}
		cwd = target.Handle.Workspace()
	}
	return AcpWorkdir{RunnerID: runnerID, Path: cwd}, nil
}

// PinAcpSessionDir gives each workdir a distinct CLI directory so a change forces a handoff.
func (a *Bots) PinAcpSessionDir(ctx context.Context, runnerID, botID string, sessionID int64, workdir AcpWorkdir) (AcpBinding, error) {
	hash := sha256.Sum256([]byte(workdir.RunnerID + "\n" + workdir.Path))
	dir := fmt.Sprintf("%d/%x", sessionID, hash[:12])
	var pin AcpBinding
	var err error
	if runnerID == runner.LocalID {
		pin, err = a.pinLocalAcpDir(ctx, botID, filepath.Join("acp-sessions", dir))
	} else {
		pin, err = a.pinMachineAcpDir(ctx, runnerID, botID, "", dir)
	}
	pin.Workdir = workdir
	return pin, err
}

// PinAcpTurn resolves the host and directory and keeps the verified connection for launch.
func (a *Bots) PinAcpTurn(ctx context.Context, runnerID, botID, cwd string) (AcpBinding, error) {
	if runnerID == runner.LocalID {
		if cwd == "" {
			return a.PinAcpWorkspace(ctx, botID)
		}
		return a.PinAcp(ctx, cwd)
	}
	return a.pinMachineAcpDir(ctx, runnerID, botID, cwd, "")
}

func (a *Bots) pinMachineAcpDir(ctx context.Context, runnerID, botID, cwd, sessionDir string) (AcpBinding, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	launcher, err := a.Catalog.remoteAcpLauncher(ctx, runnerID)
	if err != nil {
		return AcpBinding{}, err
	}
	if sessionDir != "" {
		cwd = path.Join(path.Dir(launcher.client.Info().Workspace), "acp-sessions", botID, sessionDir)
		if err := launcher.client.Call(ctx, outbound.MethodMakeDir, &outbound.MakeDirParams{Path: cwd, Recursive: new(true)}, nil); err != nil {
			return AcpBinding{}, remoteAcpPathError(err, "The ACP session directory is unavailable on the Runner.")
		}
	} else if cwd == "" {
		cwd, err = runner.PrepareMachineBotWorkspace(ctx, launcher.client, botID)
		if err != nil {
			return AcpBinding{}, remoteAcpPathError(err, "The bot workspace is unavailable on the Runner.")
		}
	}
	cwd, err = launcher.directory(ctx, cwd)
	if err != nil {
		return AcpBinding{}, remoteAcpPathError(err, "The ACP project directory is unavailable on the Runner.")
	}
	return AcpBinding{RunnerID: runnerID, HostKey: launcher.client.Info().AcpHostKey, Cwd: cwd, remote: launcher}, nil
}

func (l *remoteAcpLauncher) directory(ctx context.Context, cwd string) (string, error) {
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
		return "", errors.New("the ACP project path is not a directory")
	}
	return canonical.Path, nil
}

func remoteAcpPathError(err error, message string) error {
	if errors.Is(err, outbound.ErrOffline) || errors.Is(err, outbound.ErrUnknown) {
		message = acpRunnerOffline
	}
	return &privateError{message: message, cause: err}
}

func (l *remoteAcpLauncher) start(ctx context.Context, binding AcpBinding) (acpProcess, error) {
	args := binding.argv()
	if args == nil {
		args = []string{}
	}
	p, err := l.client.Spawn(ctx, outbound.SpawnParams{
		Command: binding.Command, Args: args, Cwd: binding.Cwd, BlockGroup: binding.ProcessGroup,
		GracefulTerm: binding.API == "oar", CaptureStderr: binding.API == "oar",
	})
	if err != nil {
		return acpProcess{}, err
	}
	var result outbound.SpawnResult
	stop := func(graceful bool) bool {
		if !graceful || ctx.Err() != nil || p.Stdin.Close() != nil {
			p.Kill()
		}
		result, err = p.Wait()
		if binding.API == "oar" && errors.Is(err, context.Canceled) {
			// Cancellation discards the spawn reply. Check the original connection before clearing its group.
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			var group outbound.AcpGroupResult
			return l.client.Call(clean, outbound.MethodAcpGroupExists, &outbound.AcpGroupParams{Group: p.Pgid}, &group) == nil && !group.Exists
		}
		return err == nil && ctx.Err() == nil && result.GroupGone
	}
	return acpProcess{stdin: p.Stdin, stdout: p.Stdout, pgid: p.Pgid, stop: stop,
		stderr: func() string { return result.Stderr }, exitCode: func() int { return result.ExitCode }}, nil
}

func remoteAcpStartFailure(err error) string {
	if failure, ok := errors.AsType[*privateError](err); ok {
		return failure.Error()
	}
	if failure, ok := errors.AsType[*env.FileError](err); ok && failure.Code == outbound.CodeProcessRunning {
		return AcpPreviousProcess
	}
	return remoteAcpPathError(err, "Could not start the ACP CLI on the Runner. Check the command on the Runner.").Error()
}

func acpLoginMessage(remote bool) string {
	if remote {
		return "Log in to the CLI on the Runner."
	}
	return acpLoginRequired
}

func cliTempDir(ctx context.Context, launcher *remoteAcpLauncher, prefix string) (string, func(), error) {
	if launcher == nil {
		dir, err := os.MkdirTemp("", prefix+"*")
		return dir, func() { _ = os.RemoveAll(dir) }, err
	}
	client := launcher.client
	var dir outbound.PathResult
	if err := client.Call(ctx, outbound.MethodTempDir, &outbound.TempDirParams{Prefix: &prefix}, &dir); err != nil {
		return "", nil, remoteAcpPathError(err, "Cannot create a temporary CLI directory on the Runner.")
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
