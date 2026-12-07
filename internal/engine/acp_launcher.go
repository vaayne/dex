package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/durable/env"
	"github.com/recally-io/dex/internal/acpproc"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/runner/outbound"
)

const (
	AcpPreviousProcess = "The previous ACP process has not exited. Check the project and the original process before sending a new message."
	acpRemoteHostGone  = "The original ACP host, home, or project directory is unavailable."
	acpRunnerOffline   = "Runner is offline"
)

type acpProcess struct {
	stdin  io.WriteCloser
	stdout io.Reader
	pgid   int
	stop   func(graceful bool) bool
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
		Program: l.program, Args: acpproc.Args(l.program, binding.Args), Cwd: binding.Cwd, Env: l.env, NewSession: l.probe,
	})
	if err != nil {
		return acpProcess{}, err
	}
	return acpProcess{stdin: p.Stdin, stdout: p.Stdout, pgid: p.Pgid, stop: p.Stop}, nil
}

func (a *Bots) localAcpLauncher(binding AcpBinding) (localAcpLauncher, error) {
	path := a.Catalog.acpPath(binding.Cwd)
	program, err := acpproc.FindProgram(binding.Command, path)
	if err != nil {
		return localAcpLauncher{}, err
	}
	env := []string{"HOME=" + a.config.Home, "PATH=" + strings.Join(path, string(os.PathListSeparator))}
	for _, key := range []string{"TMPDIR", "USER", "LOGNAME", "LANG"} {
		if value := a.config.BaseEnv[key]; value != "" {
			env = append(env, key+"="+value)
		}
	}
	return localAcpLauncher{program: program, env: env}, nil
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
	if !info.HasCapability(outbound.MethodSpawn) {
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

// PinAcpTurn resolves the host and directory and keeps the verified connection for launch.
func (a *Bots) PinAcpTurn(ctx context.Context, runnerID, botID, cwd string) (AcpBinding, error) {
	if runnerID == runner.LocalID {
		if cwd == "" {
			return a.PinAcpWorkspace(ctx, botID)
		}
		return a.PinAcp(ctx, cwd)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	launcher, err := a.Catalog.remoteAcpLauncher(ctx, runnerID)
	if err != nil {
		return AcpBinding{}, err
	}
	if cwd == "" {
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

func (a *Bots) verifyRemoteAcpTurn(ctx context.Context, binding AcpBinding) (*remoteAcpLauncher, error) {
	if binding.remote != nil {
		return binding.remote, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	launcher, err := a.Catalog.remoteAcpLauncher(ctx, binding.RunnerID)
	if err != nil {
		return nil, err
	}
	if launcher.client.Info().AcpHostKey != binding.HostKey {
		return nil, &privateError{message: acpRemoteHostGone}
	}
	cwd, err := launcher.directory(ctx, binding.Cwd)
	if err != nil {
		return nil, remoteAcpPathError(err, acpRemoteHostGone)
	}
	if cwd != binding.Cwd {
		return nil, &privateError{message: acpRemoteHostGone}
	}
	return launcher, nil
}

func (l *remoteAcpLauncher) start(ctx context.Context, binding AcpBinding) (acpProcess, error) {
	params := outbound.SpawnParams{Command: binding.Command, Cwd: binding.Cwd, BlockGroup: binding.ProcessGroup}
	args := acpproc.Args(binding.Command, binding.Args)
	if l.client.Info().HasCapability(outbound.CapabilitySpawnArgs) {
		if args == nil {
			args = []string{}
		}
		params.Args = args
	} else if binding.Args != "" || !acpproc.LegacyArgsMatch(binding.Command, args) {
		return acpProcess{}, l.updateError(ctx)
	}
	p, err := l.client.Spawn(ctx, params)
	if err != nil {
		return acpProcess{}, err
	}
	return acpProcess{stdin: p.Stdin, stdout: p.Stdout, pgid: p.Pgid, stop: func(graceful bool) bool {
		if !graceful || ctx.Err() != nil || p.Stdin.Close() != nil {
			p.Kill()
		}
		result, err := p.Wait()
		return err == nil && ctx.Err() == nil && result.GroupGone
	}}, nil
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

func acpProbeTempDir(ctx context.Context, launcher *remoteAcpLauncher) (string, func(), error) {
	client := launcher.client
	var dir outbound.PathResult
	if err := client.Call(ctx, outbound.MethodTempDir, &outbound.TempDirParams{Prefix: new("dex-acp-probe-")}, &dir); err != nil {
		return "", nil, remoteAcpPathError(err, "Cannot create an ACP probe directory on the Runner.")
	}
	if !path.IsAbs(dir.Path) || !strings.HasPrefix(path.Base(dir.Path), "dex-acp-probe-") {
		return "", nil, &privateError{message: "The Runner did not return an ACP probe directory."}
	}
	return dir.Path, func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = client.Call(cleanup, outbound.MethodRemove, &outbound.RemoveParams{Path: dir.Path, Recursive: true, Force: true}, nil)
	}, nil
}
