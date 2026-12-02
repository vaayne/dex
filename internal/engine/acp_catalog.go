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

// DetectedCLI describes a known local ACP CLI and its executable, if present.
type DetectedCLI struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Command  string `json:"command"`
	Path     string `json:"path,omitempty"`
	Detected bool   `json:"detected"`
}

var localCLIs = []DetectedCLI{
	{ID: "agy", Name: "Antigravity", Command: "agy"},
	{ID: "claude-code", Name: "Claude Code", Command: "claude-agent-acp"},
	{ID: "codex", Name: "Codex", Command: "codex-acp"},
	{ID: "gemini", Name: "Gemini CLI", Command: "gemini"},
	// PiG reserves "opencode" for the OpenCode Zen HTTP provider.
	{ID: "opencode-acp", Name: "OpenCode", Command: "opencode"},
}

// DetectLocalCLIs checks the host PATH without starting an executable.
func (c *Catalog) DetectLocalCLIs() []DetectedCLI {
	path := c.acpPath("")
	clis := slices.Clone(localCLIs)
	for i, cli := range clis {
		program, err := findACPProgram(cli.Command, path)
		if err != nil && cli.Command == "claude-agent-acp" {
			if program, err = findACPProgram("claude-code-acp", path); err == nil {
				clis[i].Command = "claude-code-acp"
			}
		}
		if err == nil {
			clis[i].Path, clis[i].Detected = program, true
		}
	}
	slices.SortStableFunc(clis, func(a, b DetectedCLI) int {
		if a.Detected == b.Detected {
			return 0
		}
		if a.Detected {
			return -1
		}
		return 1
	})
	return clis
}

func (c *Catalog) acpPath(cwd string) []string {
	base := os.Getenv("PATH")
	var login string
	if c.hostEnv != nil {
		base = cmp.Or(c.hostEnv.fallback["PATH"], base)
		if path := c.hostEnv.loginPath.Load(); path != nil {
			login = *path
		}
	}
	if login == "" || login == base {
		return acpExecutablePath(base, cwd)
	}
	return append(acpExecutablePath(login, cwd), acpExecutablePath(base, cwd)...)
}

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

// ACPModes returns the modes from the current provider's completed discovery.
func (c *Catalog) ACPModes(providerID string) []ACPMode {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.custom[providerID]
	if p == nil || p.settings.API != "acp" {
		return nil
	}
	select {
	case <-p.discovery.done:
		if modes := p.acpModes.Load(); modes != nil && p.discovery.err == nil && len(p.discovery.failures) == 0 {
			return slices.Clone(*modes)
		}
	default:
	}
	return nil
}

func streamACP(_ context.Context, model *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
	return rejectAcpRequest(model), nil
}

func (c *Catalog) fetchACPModels(ctx context.Context, p ProviderSettings) ([]*ai.Model, []ACPMode, error) {
	session, err := probeACP(ctx, p.Command, c.acpPath(""))
	if err != nil {
		return nil, nil, err
	}
	var models []*ai.Model
	addModel := func(id, name string) {
		if id == "" {
			return
		}
		m := customModel(p, id)
		m.DisplayName = cmp.Or(name, id)
		models = append(models, m)
	}
	model := acpOption(session.ConfigOptions, "model")
	if model.ID == "" {
		addModel("default", cmp.Or(p.Name, p.ID)+" CLI")
	}
	for opt := range model.choices {
		addModel(opt.Value, opt.Name)
	}
	levels := ai.ThinkingLevelMap{
		ai.ThinkingOff: nil, ai.ThinkingMinimal: nil, ai.ThinkingLow: nil, ai.ThinkingMedium: nil,
		ai.ThinkingHigh: nil, ai.ThinkingXHigh: nil, ai.ThinkingMax: nil,
	}
	reasoning := false
	for opt := range acpOption(session.ConfigOptions, "thought_level").choices {
		level := ai.ModelThinkingLevel(opt.Value)
		if _, valid := levels[level]; valid {
			levels[level] = new(opt.Value)
			reasoning = true
		}
	}
	if reasoning {
		for _, m := range models {
			m.ProviderMeta.Reasoning = true
			m.ThinkingLevelMap = levels
		}
	}
	var modes []ACPMode
	for opt := range acpOption(session.ConfigOptions, "mode").choices {
		modes = append(modes, ACPMode{ID: opt.Value, Name: cmp.Or(opt.Name, opt.Value), Description: opt.Description})
	}
	return models, modes, nil
}

func probeACP(ctx context.Context, command string, path []string) (acpSessionResult, error) {
	var session acpSessionResult
	program, err := findACPProgram(command, path)
	if err != nil {
		return session, &privateError{message: "ACP executable not found; install the CLI on the host PATH or set its absolute executable path", cause: err}
	}
	cwd, err := os.MkdirTemp("", "dex-acp-probe-*")
	if err != nil {
		return session, &privateError{message: "cannot create an ACP probe directory", cause: err}
	}
	defer os.RemoveAll(cwd)

	ctx, cancel := context.WithTimeoutCause(ctx, 10*time.Second, errors.New("ACP model discovery timed out after 10 seconds; check the CLI and its login on the host"))
	defer cancel()
	cmd := exec.CommandContext(ctx, program, acpArgs(program)...) //nolint:gosec // The Owner specifies a host executable; no shell is used.
	cmd.Dir = cwd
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
		return session, &privateError{message: "cannot open ACP input", cause: err}
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return session, &privateError{message: "cannot open ACP output", cause: err}
	}
	defer stdout.Close()
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return session, context.Cause(ctx)
		}
		return session, &privateError{message: "cannot start the ACP executable; check that it runs on the host", cause: err}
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
		return session, errors.New(acpFailure(err, ""))
	}
	if ctx.Err() != nil {
		return session, context.Cause(ctx)
	}
	if err != nil {
		return session, &privateError{message: acpFailure(err, "invalid ACP initialize response; check the CLI and its login on the host"), cause: err}
	}
	err = p.call(2, "session/new", map[string]any{"cwd": cwd, "mcpServers": []any{}}, &session, nil)
	switch {
	case errors.Is(err, errAcpPermission):
		return session, &privateError{message: acpFailure(err, ""), cause: err}
	case ctx.Err() != nil:
		return session, context.Cause(ctx)
	case acpErrorCode(err) == -32000:
		return session, &privateError{message: acpLoginRequired, cause: err}
	case err != nil:
		return session, &privateError{message: "Could not open an ACP session for model discovery. Check the CLI on the Dex host.", cause: err}
	case !session.validID():
		return session, errors.New("invalid ACP session ID in model discovery response")
	default:
		return session, nil
	}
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
