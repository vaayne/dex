package engine

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/recally-io/dex/internal/acpproc"
	"github.com/recally-io/dex/internal/runner/outbound"
)

type DetectedCLI = acpproc.CLI

// DetectLocalCLIs checks the host PATH without starting a CLI.
func (c *Catalog) DetectLocalCLIs(ctx context.Context) []DetectedCLI {
	return acpproc.DetectCLIs(c.localAcpPath(ctx))
}

func (c *Catalog) localAcpPath(ctx context.Context) []string {
	if c.hostEnv != nil {
		c.hostEnv.load(ctx)
	}
	return c.acpPath("")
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

func IsCLIAPI(api string) bool { return api == "acp" || api == "oar" }

// IsACP keeps existing CLI admission and recovery callers compatible.
func (c *Catalog) IsACP(providerID string) bool { return c.IsCLI(providerID) }

func (c *Catalog) IsCLI(providerID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.custom[providerID]
	return p != nil && IsCLIAPI(p.settings.API)
}

// ACPMode is an execution mode listed by a CLI.
type ACPMode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type acpDiscovery struct {
	modes    []ACPMode
	commands []ACPCommand
	canSteer bool
}

func (c *Catalog) acpRuntime(providerID string) acpDiscovery {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r := c.custom[providerID]; r != nil {
		if r.settings.API == "oar" {
			return acpDiscovery{modes: []ACPMode{{ID: "full-access", Name: "Full access"}}}
		}
		if state := r.acp.Load(); state != nil {
			return *state
		}
	}
	return acpDiscovery{}
}

// ACPModes returns a copy of the last mode list reported by the provider.
func (c *Catalog) ACPModes(providerID string) []ACPMode {
	return slices.Clone(c.acpRuntime(providerID).modes)
}

// ACPCommands returns a copy of the last command list reported by the provider.
func (c *Catalog) ACPCommands(providerID string) []ACPCommand {
	return slices.Clone(c.acpRuntime(providerID).commands)
}

// ACPCanSteer reports whether the provider most recently negotiated ACP v2.
func (c *Catalog) ACPCanSteer(providerID string) bool {
	return c.acpRuntime(providerID).canSteer
}

// UpdateACPRuntime updates the in-memory view. An omitted list keeps the last list.
func (c *Catalog) UpdateACPRuntime(providerID string, canSteer bool, modes []ACPMode, commands []ACPCommand) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.custom[providerID]
	if r == nil || r.settings.API != "acp" {
		return false
	}
	for {
		prior := r.acp.Load()
		var next acpDiscovery
		if prior != nil {
			next = *prior
		}
		if next.canSteer == canSteer && (modes == nil || slices.Equal(next.modes, modes)) &&
			(commands == nil || slices.Equal(next.commands, commands)) {
			return false
		}
		next.canSteer = canSteer
		if modes != nil {
			next.modes = slices.Clone(modes)
		}
		if commands != nil {
			next.commands = slices.Clone(commands)
		}
		if r.acp.CompareAndSwap(prior, &next) {
			return true
		}
	}
}

func streamACP(_ context.Context, model *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
	return rejectAcpRequest(model), nil
}

func (c *Catalog) fetchACPModels(ctx context.Context, p ProviderSettings, registration *providerRegistration) ([]*ai.Model, error) {
	if p.API == "oar" {
		return c.fetchOARModels(ctx, p, registration)
	}
	session, err := c.probeACP(ctx, p)
	if err != nil {
		return nil, err
	}
	if registration != nil {
		registration.acp.Store(&acpDiscovery{canSteer: !session.v1, modes: session.modes, commands: session.commands})
	}
	var models []*ai.Model
	addModel := func(id, name string) {
		if id == "" || p.remoteACP() && len(p.Models) > 0 && !slices.Contains(p.Models, id) {
			return
		}
		m := acpBaseModel(p, id)
		m.DisplayName = cmp.Or(name, id)
		models = append(models, m)
	}
	model := session.config.option("model", session.v1)
	if model.Type == "" {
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
	for opt := range session.config.option("thought_level", session.v1).choices {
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
	return models, nil
}

type acpProbe struct {
	v1       bool
	config   acpConfigState
	modes    []ACPMode
	commands []ACPCommand
}

func (c *Catalog) probeACP(ctx context.Context, settings ProviderSettings) (acpProbe, error) {
	var session acpProbe
	err := c.withAcpProbe(ctx, settings, "model discovery", func(ctx context.Context, launcher acpLauncher, binding AcpBinding, remote bool) (err error) {
		session, err = probeAcpSession(ctx, launcher, binding, remote)
		return err
	})
	return session, err
}

// withAcpProbe runs probe with a short-lived CLI binding in a temporary directory
// on the provider's Runner. task names the work in the timeout message.
func (c *Catalog) withAcpProbe(ctx context.Context, settings ProviderSettings, task string, probe func(context.Context, acpLauncher, AcpBinding, bool) error) error {
	limit := 10 * time.Second
	if settings.API == "oar" {
		limit = 30 * time.Second
	}
	timeout := func(host string) error {
		return fmt.Errorf("%s %s timed out after %d seconds; check the CLI and its login on %s", strings.ToUpper(settings.API), task, int(limit.Seconds()), host)
	}
	if settings.remoteACP() {
		launcher, err := c.remoteAcpLauncher(ctx, settings.RunnerID)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeoutCause(ctx, limit, timeout("the Runner"))
		defer cancel()
		cwd, cleanup, err := cliTempDir(ctx, launcher, "dex-acp-probe-")
		if err != nil {
			return err
		}
		defer cleanup()
		cwd, err = launcher.directory(ctx, cwd)
		if err != nil {
			return remoteAcpPathError(err, "The ACP probe directory is unavailable on the Runner.")
		}
		return probe(ctx, launcher, AcpBinding{API: settings.API, Command: settings.Command, Args: settings.Args, Cwd: cwd, remote: launcher}, true)
	}

	path := c.localAcpPath(ctx)
	program, env, err := acpproc.ResolveProgram(settings.Command, path, os.LookupEnv)
	if err != nil {
		return &privateError{message: "ACP executable not found; install the CLI on the host PATH or set its absolute executable path", cause: err}
	}
	cwd, err := os.MkdirTemp("", "dex-acp-probe-*")
	if err != nil {
		return &privateError{message: "cannot create an ACP probe directory", cause: err}
	}
	defer os.RemoveAll(cwd)

	ctx, cancel := context.WithTimeoutCause(ctx, limit, timeout("the host"))
	defer cancel()
	return probe(ctx, localAcpLauncher{program: program, env: env, probe: true}, AcpBinding{API: settings.API, Command: settings.Command, Args: settings.Args, Cwd: cwd}, false)
}

func probeAcpSession(ctx context.Context, launcher acpLauncher, binding AcpBinding, remote bool) (acpProbe, error) {
	var session acpProbe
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
	p := acpRPC{ctx: ctx, out: proc.stdin, in: bufio.NewReader(proc.stdout), cancel: cancel, antigravity: isAntigravityCLI(binding.Command)}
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
	err = p.callSession(2, "session/new", map[string]any{"cwd": binding.Cwd, "mcpServers": []any{}})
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
	}
	return acpProbe{v1: p.v1, config: p.config, modes: p.acpModes(), commands: p.commands}, nil
}
