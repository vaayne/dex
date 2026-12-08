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

// IsACP reports whether the catalog has an ACP provider with this ID.
func (c *Catalog) IsACP(providerID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.custom[providerID]
	return p != nil && p.settings.API == "acp"
}

type acpDiscovery struct {
	acpCapabilities
	modes    []ACPMode
	commands []ACPCommand
}

// ACPProtocolVersion returns the version found by discovery, or zero if not known.
func (c *Catalog) ACPProtocolVersion(providerID string) int {
	return c.acpDiscovery(providerID).protocolVersion
}

// ACPModes returns the modes from the current provider's completed discovery.
func (c *Catalog) ACPModes(providerID string) []ACPMode {
	return slices.Clone(c.acpDiscovery(providerID).modes)
}

// ACPCommands returns the slash commands from the current provider's completed discovery.
func (c *Catalog) ACPCommands(providerID string) []ACPCommand {
	return slices.Clone(c.acpDiscovery(providerID).commands)
}

func (c *Catalog) acpDiscovery(providerID string) acpDiscovery {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.custom[providerID]
	if p != nil && p.settings.API == "acp" {
		select {
		case <-p.discovery.done:
			if report := p.acp.Load(); report != nil && p.discovery.err == nil && p.discovery.failures[providerID] == "" {
				return *report
			}
		default:
		}
	}
	return acpDiscovery{}
}

func streamACP(_ context.Context, model *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
	return rejectAcpRequest(model), nil
}

func (c *Catalog) fetchACPModels(ctx context.Context, p ProviderSettings) ([]*ai.Model, acpDiscovery, error) {
	session, err := c.probeACP(ctx, p)
	if err != nil {
		return nil, acpDiscovery{}, err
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
	var modes []ACPMode
	for opt := range session.config.option("mode", session.v1).choices {
		modes = append(modes, ACPMode{ID: opt.Value, Name: cmp.Or(opt.Name, opt.Value), Description: opt.Description})
	}
	return models, acpDiscovery{acpCapabilities: session.acpCapabilities, modes: modes, commands: session.commands}, nil
}

type acpProbe struct {
	acpCapabilities
	ID       string
	config   acpConfigState
	commands []ACPCommand
}

func (c *Catalog) probeACP(ctx context.Context, settings ProviderSettings) (acpProbe, error) {
	if settings.remoteACP() {
		launcher, err := c.remoteAcpLauncher(ctx, settings.RunnerID)
		if err != nil {
			return acpProbe{}, err
		}
		ctx, cancel := context.WithTimeoutCause(ctx, 10*time.Second, errors.New("ACP model discovery timed out after 10 seconds; check the CLI and its login on the Runner"))
		defer cancel()
		cwd, cleanup, err := acpProbeTempDir(ctx, launcher)
		if err != nil {
			return acpProbe{}, err
		}
		defer cleanup()
		cwd, err = launcher.directory(ctx, cwd)
		if err != nil {
			return acpProbe{}, remoteAcpPathError(err, "The ACP probe directory is unavailable on the Runner.")
		}
		return probeAcpSession(ctx, launcher, AcpBinding{Command: settings.Command, Args: settings.Args, Cwd: cwd}, true)
	}

	path := c.localAcpPath(ctx)
	program, err := acpproc.FindProgram(settings.Command, path)
	if err != nil {
		return acpProbe{}, &privateError{message: "ACP executable not found; install the CLI on the host PATH or set its absolute executable path", cause: err}
	}
	cwd, err := os.MkdirTemp("", "dex-acp-probe-*")
	if err != nil {
		return acpProbe{}, &privateError{message: "cannot create an ACP probe directory", cause: err}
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
	return probeAcpSession(ctx, localAcpLauncher{program: program, env: env, probe: true}, AcpBinding{Args: settings.Args, Cwd: cwd}, false)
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
	p := acpRPC{ctx: ctx, out: proc.stdin, in: bufio.NewReader(proc.stdout), cancel: cancel}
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
	p.onMetadata = func(update AcpMetadata) {
		if update.Commands != nil {
			session.commands = update.Commands
		}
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
	if session.commands == nil {
		// Cancel the probe process to interrupt the read if no list arrives in time.
		timedOut := make(chan struct{})
		timer := time.AfterFunc(500*time.Millisecond, func() {
			cancel()
			close(timedOut)
		})
		_ = p.receive(0, nil, func(acpNotification, bool) bool { return session.commands != nil })
		if !timer.Stop() {
			<-timedOut
		}
	}
	session.ID, session.acpCapabilities, session.config = p.sessionID, p.acpCapabilities, p.config
	return session, nil
}
