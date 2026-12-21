package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/runtime"
	"github.com/vaayne/dex/oar/runtime/antigravity"
	"github.com/vaayne/dex/oar/runtime/codex"
)

// Runtime describes a detected Go OAR provider executable.
type Runtime struct {
	ID                  string                                 `json:"id"`
	Command             string                                 `json:"command"`
	Version             string                                 `json:"version,omitempty"`
	Capabilities        []string                               `json:"capabilities"`
	SessionCapabilities *contract.SessionCapabilities          `json:"sessionCapabilities,omitempty"`
	Declaration         *contract.SessionCapabilityDeclaration `json:"declaration,omitempty"`
	Available           bool                                   `json:"available"`
}

var ErrNotFound = runtime.ErrNotFound

// Detect probes the native executables for the registered OAR runtimes.
func Detect(ctx context.Context) ([]Runtime, error) {
	registry := runtime.NewRegistry(codex.NewAdaptor(), antigravity.NewAdaptor())
	adapters := registry.Adapters()
	out := make([]Runtime, 0, len(adapters))
	for _, adapter := range adapters {
		id := adapter.ID()
		executable := id
		if id == antigravity.RuntimeID {
			executable = antigravity.Executable
		}
		path, err := exec.LookPath(executable)
		if err != nil {
			out = append(out, Runtime{ID: id, Command: executable, Available: false})
			continue
		}
		raw := probeVersion(ctx, path)
		version := runtime.VersionNumber(raw)
		if version == "" {
			version = strings.TrimSpace(raw)
		}
		declaration := adapter.Declaration(version)
		caps := adapter.SessionCapabilities()
		out = append(out, Runtime{ID: id, Command: path, Version: version, Available: true,
			Capabilities: runtimeCapabilities(declaration), SessionCapabilities: &caps, Declaration: &declaration})
	}
	return out, nil
}

func probeVersion(ctx context.Context, path string) string {
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	b, err := exec.CommandContext(c, path, "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// CommandSpec starts one provider process. Arguments and cwd are passed verbatim.
type CommandSpec struct {
	Runtime string
	Command string
	Args    []string
	CWD     string
	Env     []string
}

// Process exposes stdout and stderr while preserving the provider exit status.
type Process struct {
	Cmd    *exec.Cmd
	Stdout io.ReadCloser
	Stderr io.ReadCloser
}

func fixedProviderCommand(runtime, command string) (string, error) {
	executable := runtime
	if runtime == antigravity.RuntimeID {
		executable = antigravity.Executable
	}
	if runtime != codex.RuntimeID && runtime != antigravity.RuntimeID {
		return "", errors.New("oar: runtime must be codex or antigravity")
	}
	fixed, err := exec.LookPath(executable)
	if err != nil {
		return "", fmt.Errorf("oar: %s executable unavailable: %w", runtime, ErrNotFound)
	}
	if command == "" {
		command = fixed
	}
	if filepath.Clean(command) != filepath.Clean(fixed) {
		return "", errors.New("oar: command does not match detected provider executable")
	}
	return fixed, nil
}

func validateArgs(args []string) error {
	for _, arg := range args {
		if strings.IndexByte(arg, 0) >= 0 {
			return errors.New("oar: argument contains NUL byte")
		}
	}
	return nil
}

func StartProcess(ctx context.Context, spec CommandSpec) (*Process, error) {
	fixedPath, err := fixedProviderCommand(spec.Runtime, spec.Command)
	if err != nil {
		return nil, err
	}
	if err := validateArgs(spec.Args); err != nil {
		return nil, err
	}
	// fixedPath is restricted to the LookPath result for codex or agy above.
	cmd := exec.CommandContext(ctx, fixedPath) // #nosec G204 -- executable is fixed and validated above
	cmd.Args = append([]string{fixedPath}, spec.Args...)
	if spec.CWD != "" {
		cmd.Dir = filepath.Clean(spec.CWD)
	}
	if spec.Env != nil {
		cmd.Env = spec.Env
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &Process{Cmd: cmd, Stdout: stdout, Stderr: stderr}, nil
}

func (p *Process) Wait() (int, error) {
	err := p.Cmd.Wait()
	if err == nil {
		return 0, nil
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return ee.ExitCode(), err
	}
	return -1, err
}

// runtimeCapabilities lists the control actions a provider declaration accepts.
func runtimeCapabilities(decl contract.SessionCapabilityDeclaration) []string {
	out := []string{"record", "command", "event", "response", "session.start", "session.resume", "session.cancel", "transcript"}
	refused := func(option contract.RefusableSessionOption) bool {
		_, ok := decl.RefusedSessionOptions[option]
		return ok
	}
	for _, action := range contract.CoreControlActions {
		switch action {
		case "compact":
			if decl.ManualCompaction == nil || decl.ManualCompaction.Kind != "supported" {
				continue
			}
		case "goal_set", "goal_read", "goal_clear":
			if refused(contract.OptionGoals) {
				continue
			}
		case "steer":
			if decl.Steer == nil || !*decl.Steer {
				continue
			}
		case "stop_task":
			if decl.StopTask == nil || !*decl.StopTask {
				continue
			}
		}
		out = append(out, action)
	}
	return out
}
