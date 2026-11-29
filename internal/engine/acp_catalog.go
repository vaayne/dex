package engine

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

// IsACP reports whether the catalog has a local ACP provider with this ID.
func (c *Catalog) IsACP(providerID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.custom[providerID]
	return p != nil && p.settings.API == "acp"
}

// ACPProvider returns a copy of a registered local ACP provider's settings.
func (c *Catalog) ACPProvider(providerID string) (ProviderSettings, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.custom[providerID]
	if p == nil || p.settings.API != "acp" {
		return ProviderSettings{}, false
	}
	settings := p.settings
	settings.Models = slices.Clone(settings.Models)
	return settings, true
}

func streamACP(_ context.Context, model *ai.Model, request ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
	return acpProjection(model, request.FrozenContext()), nil
}

func fetchACPModels(ctx context.Context, p ProviderSettings) ([]*ai.Model, error) {
	if err := probeACP(ctx, p.Command); err != nil {
		return nil, err
	}
	m := customModel(p, "default")
	m.DisplayName = cmp.Or(p.Name, p.ID) + " CLI"
	return []*ai.Model{m}, nil
}

func probeACP(ctx context.Context, command string) error {
	path := acpExecutablePath(os.Getenv("PATH"), "")
	program, err := findACPProgram(command, path)
	if err != nil {
		return &privateError{message: "ACP executable not found; install the CLI on the host PATH or set its absolute executable path", cause: err}
	}

	ctx, cancel := context.WithTimeoutCause(ctx, 5*time.Second, errors.New("ACP initialize timed out after 5 seconds; check the CLI and its login on the host"))
	defer cancel()
	cmd := exec.CommandContext(ctx, program, acpArgs(program)...) //nolint:gosec // The Owner specifies a host executable; no shell is used.
	cmd.Env = []string{"PATH=" + strings.Join(path, string(os.PathListSeparator))}
	for _, key := range []string{"HOME", "USER", "LOGNAME", "LANG", "TMPDIR"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// Close the pipes on timeout even if a descendant still holds them open.
	// Stop the process group before Wait can reap its leader.
	cmd.Cancel = nil
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return &privateError{message: "cannot open ACP input", cause: err}
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return &privateError{message: "cannot open ACP output", cause: err}
	}
	defer stdout.Close()
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return &privateError{message: "cannot start the ACP executable; check that it runs on the host", cause: err}
	}
	defer func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	}()
	stop := context.AfterFunc(ctx, func() {
		_ = stdin.Close()
		_ = stdout.Close()
	})
	defer stop()

	p := acpRPC{out: stdin, in: bufio.NewReader(stdout), cancel: cancel}
	err = p.initialize()
	if errors.Is(err, errAcpPermission) {
		return errors.New(acpFailure(err, ""))
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if errors.Is(err, errAcpTransport) {
		return &privateError{message: "invalid ACP initialize response; check the CLI and its login on the host", cause: err}
	}
	return err
}

func findACPProgram(command string, path []string) (string, error) {
	if filepath.IsAbs(command) {
		return exec.LookPath(command)
	}
	if command != "" && !strings.ContainsRune(command, filepath.Separator) {
		for _, dir := range path {
			if program, err := exec.LookPath(filepath.Join(dir, command)); err == nil {
				return program, nil
			}
		}
	}
	return "", exec.ErrNotFound
}
