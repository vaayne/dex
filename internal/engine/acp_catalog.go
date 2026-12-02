package engine

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/recally-io/dex/internal/acpproc"
	"github.com/recally-io/dex/internal/runner/outbound"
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
		program, err := acpproc.FindProgram(cli.Command, path)
		if err != nil && cli.Command == "claude-agent-acp" {
			if program, err = acpproc.FindProgram("claude-code-acp", path); err == nil {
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
		return acpproc.ExecutablePath(base, cwd)
	}
	return append(acpproc.ExecutablePath(login, cwd), acpproc.ExecutablePath(base, cwd)...)
}

// IsACP reports whether the catalog has an ACP provider with this ID.
func (c *Catalog) IsACP(providerID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.custom[providerID]
	return p != nil && p.settings.API == "acp"
}

// ACPProvider returns a copy of a registered ACP provider's settings.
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
	session, err := c.probeACP(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	var models []*ai.Model
	addModel := func(id, name string) {
		if id == "" || p.remoteACP() && len(p.Models) > 0 && !slices.Contains(p.Models, id) {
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

func (c *Catalog) probeACP(ctx context.Context, settings ProviderSettings) (acpSessionResult, error) {
	if settings.remoteACP() {
		ctx, cancel := context.WithTimeoutCause(ctx, 10*time.Second, errors.New("ACP model discovery timed out after 10 seconds; check the CLI and its login on the Runner"))
		defer cancel()
		launcher, err := c.remoteAcpLauncher(ctx, settings.RunnerID)
		if err != nil {
			return acpSessionResult{}, err
		}
		cwd, cleanup, err := acpProbeTempDir(ctx, launcher)
		if err != nil {
			return acpSessionResult{}, err
		}
		defer cleanup()
		cwd, err = launcher.directory(ctx, cwd)
		if err != nil {
			return acpSessionResult{}, remoteAcpPathError(err, "The ACP probe directory is unavailable on the Runner.")
		}
		return probeAcpSession(ctx, launcher, AcpBinding{Command: settings.Command, Cwd: cwd}, true)
	}

	path := c.acpPath("")
	program, err := acpproc.FindProgram(settings.Command, path)
	if err != nil {
		return acpSessionResult{}, &privateError{message: "ACP executable not found; install the CLI on the host PATH or set its absolute executable path", cause: err}
	}
	cwd, err := os.MkdirTemp("", "dex-acp-probe-*")
	if err != nil {
		return acpSessionResult{}, &privateError{message: "cannot create an ACP probe directory", cause: err}
	}
	defer os.RemoveAll(cwd)

	env := []string{"PATH=" + strings.Join(path, string(os.PathListSeparator))}
	for _, key := range []string{"HOME", "USER", "LOGNAME", "LANG", "TMPDIR"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	ctx, cancel := context.WithTimeoutCause(ctx, 10*time.Second, errors.New("ACP model discovery timed out after 10 seconds; check the CLI and its login on the host"))
	defer cancel()
	return probeAcpSession(ctx, localAcpLauncher{program: program, env: env, probe: true}, AcpBinding{Cwd: cwd}, false)
}

func probeAcpSession(ctx context.Context, launcher acpLauncher, binding AcpBinding, remote bool) (acpSessionResult, error) {
	var session acpSessionResult
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	proc, err := launcher.start(ctx, binding)
	if err != nil {
		if ctx.Err() != nil {
			return session, context.Cause(ctx)
		}
		message := "cannot start the ACP executable; check that it runs on the host"
		if remote {
			message = remoteAcpStartFailure(err)
		}
		return session, &privateError{message: message, cause: err}
	}
	defer proc.stop(false)

	host, cliHost := "the host", "the Dex host"
	if remote {
		host, cliHost = "the Runner", "the Runner"
	}
	p := acpRPC{out: proc.stdin, in: bufio.NewReader(proc.stdout), cancel: cancel}
	err = p.initialize()
	if errors.Is(err, errAcpPermission) {
		return session, errors.New(acpFailure(err, ""))
	}
	if ctx.Err() != nil {
		return session, context.Cause(ctx)
	}
	if err != nil {
		if remote && errors.Is(err, outbound.ErrUnknown) {
			return session, &privateError{message: "The Runner connection ended during ACP model discovery.", cause: err}
		}
		return session, &privateError{message: acpFailure(err, "invalid ACP initialize response; check the CLI and its login on "+host), cause: err}
	}
	err = p.call(2, "session/new", map[string]any{"cwd": binding.Cwd, "mcpServers": []any{}}, &session, nil)
	switch {
	case errors.Is(err, errAcpPermission):
		return session, &privateError{message: acpFailure(err, ""), cause: err}
	case ctx.Err() != nil:
		return session, context.Cause(ctx)
	case acpErrorCode(err) == -32000:
		return session, &privateError{message: acpLoginMessage(remote), cause: err}
	case remote && errors.Is(err, outbound.ErrUnknown):
		return session, &privateError{message: "The Runner connection ended during ACP model discovery.", cause: err}
	case err != nil:
		return session, &privateError{message: "Could not open an ACP session for model discovery. Check the CLI on " + cliHost + ".", cause: err}
	case !session.validID():
		return session, errors.New("invalid ACP session ID in model discovery response")
	default:
		return session, nil
	}
}
