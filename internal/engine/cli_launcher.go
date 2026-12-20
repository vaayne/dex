package engine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/durable/env"
	"github.com/recally-io/dex/internal/cliproc"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/runner/outbound"
	"github.com/recally-io/dex/oar"
)

const (
	CLIPreviousProcess = "The previous CLI process has not exited. Check the project and the original process before sending a new message."
	cliRunnerOffline   = "Runner is offline"
)

type cliProcess struct {
	stdout io.Reader
	pgid   int
	stop   func(graceful bool) outbound.SpawnResult
}

type localCLILauncher struct {
	program string
	env     []string
	probe   bool
}

func (binding CLIBinding) start(ctx context.Context, args []string) (cliProcess, error) {
	if binding.remote != nil {
		return binding.startRemote(ctx, args)
	}
	if binding.Runtime == "codex" && len(args) > 0 && args[0] == "run" && filepath.Base(binding.local.program) == "oar" {
		if _, err := exec.LookPath("codex"); err == nil {
			if proc, err := startGoCodexOARProcess(ctx, binding, args); err == nil {
				return proc, nil
			}
		}
	}
	l := binding.local
	p, err := cliproc.Start(ctx, cliproc.Spec{
		Program: l.program, Args: args, Cwd: binding.Cwd, Env: l.env, NewSession: l.probe,
	})
	if err != nil {
		return cliProcess{}, err
	}
	return cliProcess{stdout: p.Stdout, pgid: p.Pgid, stop: func(graceful bool) outbound.SpawnResult {
		gone := p.Stop(graceful)
		return outbound.SpawnResult{GroupGone: gone, Stderr: p.Stderr(), ExitCode: p.ExitCode()}
	}}, nil
}

// startGoCodexOARProcess runs Codex through the Go OAR app-server adaptor
// instead of the Node OAR CLI. It parses the OAR CLI run arguments built by
// oarArgs and relays app-server notifications as engine-compatible OAR JSONL.
func startGoCodexOARProcess(ctx context.Context, binding CLIBinding, args []string) (cliProcess, error) {
	spec, err := oar.ParseRunArgs(args)
	if err != nil {
		return cliProcess{}, err
	}
	if spec.Runtime != "codex" {
		return cliProcess{}, fmt.Errorf("go oar: unsupported runtime %q", spec.Runtime)
	}
	reader, writer := io.Pipe()
	run, err := oar.StartCodexAppServer(ctx, spec, binding.Cwd, binding.local.env, writer)
	if err != nil {
		_ = writer.Close()
		_ = reader.Close()
		return cliProcess{}, err
	}
	go func() {
		<-run.Finished()
		result := run.Result()
		oar.WriteCodexOutcome(writer, result.Err, result.Stderr)
		_ = writer.Close()
	}()
	return cliProcess{stdout: reader, pgid: run.PID(), stop: func(graceful bool) outbound.SpawnResult {
		if !graceful {
			run.Kill()
		}
		waitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		result := run.Wait(waitCtx)
		exitCode := result.ExitCode
		if result.Err != nil && exitCode == 0 {
			exitCode = 1
		}
		return outbound.SpawnResult{GroupGone: true, Stderr: result.Stderr, ExitCode: exitCode}
	}}, nil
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
	info := client.Info()
	if !info.HasCapability(outbound.MethodSpawn) {
		name, err := c.cliRunners.Name(ctx, id)
		return nil, &privateError{message: fmt.Sprintf("Update dex-agent on %s to use CLI", cmp.Or(name, id)), cause: err}
	}
	if info.CLIHostKey == "" {
		return nil, &privateError{message: "The Runner cannot identify its CLI host"}
	}
	return client, nil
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
	client, err := a.Catalog.remoteCLILauncher(ctx, runnerID)
	if err != nil || client.Info().CLIHostKey != hostKey {
		return false
	}
	var result outbound.CLIGroupResult
	err = client.Call(ctx, outbound.MethodCLIGroupExists, &outbound.CLIGroupParams{Group: group}, &result)
	return err == nil && !result.Exists
}

func (a *Bots) cliWorkdir(ctx context.Context, botID, runnerID, cwd string) (string, error) {
	envs := a.environments(botID)
	if envs == nil {
		return "", ErrClosed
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

func (binding CLIBinding) startRemote(ctx context.Context, args []string) (cliProcess, error) {
	client := binding.remote
	p, err := client.Spawn(ctx, outbound.SpawnParams{
		Command: binding.Command, Args: args, Cwd: binding.Cwd, BlockGroup: binding.ProcessGroup,
	})
	if err != nil {
		return cliProcess{}, err
	}
	stop := func(graceful bool) outbound.SpawnResult {
		if !graceful || ctx.Err() != nil {
			p.Kill()
		}
		result, err := p.Wait()
		if errors.Is(err, context.Canceled) {
			// Cancellation discards the spawn reply. Check the original connection before clearing its group.
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			var group outbound.CLIGroupResult
			result.GroupGone = client.Call(clean, outbound.MethodCLIGroupExists, &outbound.CLIGroupParams{Group: p.Pgid}, &group) == nil && !group.Exists
		} else if err != nil || ctx.Err() != nil {
			result.GroupGone = false
		}
		return result
	}
	return cliProcess{stdout: p.Stdout, pgid: p.Pgid, stop: stop}, nil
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
