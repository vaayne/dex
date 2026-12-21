package engine

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/recally-io/dex/internal/cliproc"
	"github.com/recally-io/dex/internal/dexoar"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/runner/outbound"
)

const (
	dexOARCommand          = "dex-oar"
	defaultDexOARIdleLimit = 5 * time.Minute
)

func usesDexOAR(command string) bool {
	return command == dexOARCommand
}

func (c *Catalog) dexOARSupervisor() *dexoar.Supervisor {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dexoarSup != nil {
		return c.dexoarSup
	}
	cfg := c.dexoarCfg
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = defaultDexOARIdleLimit
	}
	if len(cfg.SearchDirs) == 0 {
		cfg.SearchDirs = c.cliPath("")
	}
	if len(cfg.Env) == 0 {
		envList := []string{"PATH=" + strings.Join(cfg.SearchDirs, string(os.PathListSeparator))}
		for _, key := range []string{"HOME", "TMPDIR", "USER", "LOGNAME", "LANG"} {
			var value string
			var ok bool
			if key == "HOME" && c.hostEnv != nil && c.hostEnv.home != "" {
				value, ok = c.hostEnv.home, true
			} else {
				value, ok = os.LookupEnv(key)
			}
			if ok {
				envList = append(envList, key+"="+value)
			}
		}
		cfg.Env = envList
	}
	c.dexoarSup = dexoar.NewSupervisor(cfg)
	return c.dexoarSup
}

func (c *Catalog) dexOARAPI(ctx context.Context, runnerID string) (*dexoar.API, error) {
	if runnerID != "" && runnerID != runner.LocalID {
		client, err := c.remoteCLILauncher(ctx, runnerID)
		if err != nil {
			return nil, err
		}
		if !client.Info().HasCapability(outbound.CapDexOAR) {
			return nil, outbound.ErrDexOARUnsupported
		}
		return client.DexOAR(), nil
	}
	client, err := c.dexOARSupervisor().Client(ctx)
	if err != nil {
		return nil, err
	}
	return client.API(), nil
}

func declaredToOARCaps(d *dexoar.DeclaredCapabilities) oarCapabilities {
	if d == nil {
		return oarCapabilities{}
	}
	return oarCapabilities{
		Images:     d.Images,
		Transports: d.MCPTransports,
		Refused:    d.RefusedSessionOptions,
	}
}

func (c *Catalog) dexOARInstallation(ctx context.Context, b CLIBinding, r *providerRegistration) (oarCapabilities, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	api, err := c.dexOARAPI(ctx, b.RunnerID)
	if err != nil {
		return oarCapabilities{}, dexOARUserError(err, b.remote != nil)
	}
	rows, err := api.Installation(ctx, b.Runtime, 15*time.Second)
	if err != nil {
		return oarCapabilities{}, errors.New(oarError("OAR installation failed", err.Error(), b))
	}
	if len(rows) != 1 || rows[0].RuntimeID != b.Runtime {
		return oarCapabilities{}, errors.New("invalid OAR installation report")
	}
	row := rows[0]
	if row.Error != "" {
		return oarCapabilities{}, errors.New(oarError("OAR installation failed", row.Error, b))
	}
	if row.Installation == nil {
		return oarCapabilities{}, errors.New("OAR reported no installation")
	}
	if row.Installation.Kind != "available" {
		return oarCapabilities{}, errors.New(oarError("OAR installation "+row.Installation.Kind, row.Installation.Reason, b))
	}
	caps := declaredToOARCaps(row.Capabilities)
	if r != nil {
		r.oar.Store(&caps)
	}
	return caps, nil
}

func dexOARUserError(err error, remote bool) error {
	host := "the Dex host"
	if remote {
		host = "the Runner"
	}
	switch {
	case errors.Is(err, dexoar.ErrNodeNotFound):
		return &privateError{message: "Node.js 24 or newer is required on " + host + ".", cause: err}
	case errors.Is(err, dexoar.ErrNodeUnsupported):
		return &privateError{message: "Upgrade Node.js to version 24 or newer on " + host + ".", cause: err}
	default:
		return err
	}
}

func (c *Catalog) fetchDexOARModels(ctx context.Context, p ProviderSettings, r *providerRegistration) ([]*ai.Model, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	runnerID := cmp.Or(p.RunnerID, runner.LocalID)
	b := CLIBinding{Command: p.Command, Runtime: p.Args, RunnerID: runnerID}
	if p.remoteCLI() {
		client, err := c.remoteCLILauncher(ctx, p.RunnerID)
		if err != nil {
			return nil, err
		}
		b.remote = client
		b.Cwd = client.Info().Workspace
	} else {
		cwd, err := os.MkdirTemp("", "dex-cli-probe-*")
		if err != nil {
			return nil, &privateError{message: "cannot create a CLI probe directory", cause: err}
		}
		defer os.RemoveAll(cwd)
		b.Cwd = cwd
	}
	caps, err := c.dexOARInstallation(ctx, b, r)
	if err != nil {
		return nil, err
	}
	api, err := c.dexOARAPI(ctx, runnerID)
	if err != nil {
		return nil, dexOARUserError(err, b.remote != nil)
	}
	report, err := api.Models(ctx, b.Runtime, b.Cwd, 30*time.Second)
	if err != nil {
		return nil, errors.New(oarError("OAR models failed", err.Error(), b))
	}
	if report.Models == nil {
		return nil, errors.New("invalid OAR models report")
	}
	switch report.Models.Kind {
	case "ok":
	case "unauthenticated":
		return nil, errors.New(cliLoginMessage(b.remote != nil))
	default:
		return nil, errors.New(oarError("OAR cannot list models", report.Models.Reason, b))
	}
	models := make([]*ai.Model, 0, len(report.Models.Models))
	for _, item := range report.Models.Models {
		if len(item.Disabled) > 0 && string(item.Disabled) != "null" || item.ID == "" {
			continue
		}
		m := cliBaseModel(p, item.ID)
		m.DisplayName = cmp.Or(item.DisplayName, item.ID)
		if caps.Images {
			m.Input = append(m.Input, ai.ModelInputImage)
			m.Capabilities.SupportsImages = true
		}
		if len(item.EffortLevels) > 0 {
			levels := ai.ThinkingLevelMap{
				ai.ThinkingOff: nil, ai.ThinkingMinimal: nil, ai.ThinkingLow: nil,
				ai.ThinkingMedium: nil, ai.ThinkingHigh: nil, ai.ThinkingXHigh: nil, ai.ThinkingMax: nil,
			}
			for _, level := range item.EffortLevels {
				key := ai.ModelThinkingLevel(level)
				if _, ok := levels[key]; ok {
					levels[key] = new(level)
					m.ProviderMeta.Reasoning = true
					m.ThinkingLevelMap = levels
				}
			}
		}
		if item.Default {
			models = append([]*ai.Model{m}, models...)
		} else {
			models = append(models, m)
		}
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("OAR reported no enabled models for %s", p.Args)
	}
	return models, nil
}

func (c *Catalog) probeDexOARQuota(ctx context.Context, r *providerRegistration) (CLIQuota, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	runnerID := cmp.Or(r.settings.RunnerID, runner.LocalID)
	api, err := c.dexOARAPI(ctx, runnerID)
	if err != nil {
		return CLIQuota{}, dexOARUserError(err, r.settings.remoteCLI())
	}
	report, err := api.AccountUsage(ctx, r.settings.Args, 15*time.Second)
	if err != nil {
		return CLIQuota{}, err
	}
	var u oarAccount
	if len(report.AccountUsage) > 0 {
		if err := json.Unmarshal(report.AccountUsage, &u); err != nil {
			return CLIQuota{}, errors.New("OAR returned an invalid account usage report")
		}
	}
	quota := CLIQuota{Windows: []CLIQuotaWindow{}}
	switch u.Kind {
	case "unsupported":
		return quota, nil
	case "reauth_required":
		return CLIQuota{}, errors.New(cliLoginMessage(r.settings.remoteCLI()))
	case "available":
		quota.Supported, quota.Plan, quota.RateLimited = true, u.Plan, u.Limited
		for _, w := range u.Windows {
			quota.Windows = append(quota.Windows, CLIQuotaWindow{
				Label: cmp.Or(w.Label, w.ID), UsedPercent: w.Ratio * 100,
				DurationMs: max(0, w.Duration), ResetsAt: w.Reset,
			})
		}
		return quota, nil
	default:
		return CLIQuota{}, errors.New("OAR could not read account usage")
	}
}

// dexOARRuntimes lists runtime installations and best-effort login status via dex-oar.
func (c *Catalog) dexOARRuntimes(ctx context.Context, runnerID string) ([]OARRuntime, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	api, err := c.dexOARAPI(ctx, runnerID)
	if err != nil {
		return nil, dexOARUserError(err, runnerID != "" && runnerID != runner.LocalID)
	}
	installs, err := api.Installation(ctx, "", 15*time.Second)
	if err != nil {
		return nil, err
	}
	if len(installs) == 0 {
		return nil, errors.New("OAR could not list runtime installations")
	}
	accounts := make(map[string]string)
	accountCtx, accountCancel := context.WithTimeout(ctx, 10*time.Second)
	defer accountCancel()
	if statuses, err := api.AccountStatus(accountCtx, "", 10*time.Second); err == nil {
		for _, row := range statuses {
			if row.Error == "" && row.Status != nil && (row.Status.Kind == "logged_in" || row.Status.Kind == "logged_out") {
				accounts[row.RuntimeID] = row.Status.Kind
			}
		}
	}
	runtimes := make([]OARRuntime, 0, len(installs))
	for _, row := range installs {
		if !validOARRuntimeID(row.RuntimeID) {
			continue
		}
		rt := OARRuntime{ID: row.RuntimeID, Installation: "unknown", Status: "unknown"}
		if row.Installation != nil {
			switch row.Installation.Kind {
			case "available", "not_found", "unsupported":
				rt.Installation = row.Installation.Kind
				rt.Version = cmp.Or(row.Installation.Version, row.Installation.InstalledVersion)
				rt.Command = row.Installation.Command
			}
		}
		if status := accounts[row.RuntimeID]; status != "" && rt.Installation == "available" {
			rt.Status = status
		}
		runtimes = append(runtimes, rt)
	}
	return runtimes, nil
}

// setupDexOAR runs runtime install or login through dex-oar.
func (c *Catalog) setupDexOAR(ctx context.Context, runnerID, action, runtimeID, line string, emit func(OAREvent) error) error {
	switch {
	case !validOARRuntimeID(runtimeID):
		return errors.Join(ErrInvalidInput, errors.New("choose one OAR runtime"))
	case action != "install" && action != "login":
		return errors.Join(ErrInvalidInput, errors.New("choose install or sign in"))
	case line != "" && (action != "install" || runtimeID != "opencode" || (line != "v1" && line != "v2")):
		return errors.Join(ErrInvalidInput, errors.New("choose a valid OpenCode release line"))
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	api, err := c.dexOARAPI(ctx, runnerID)
	if err != nil {
		return dexOARUserError(err, runnerID != "" && runnerID != runner.LocalID)
	}
	if action == "install" {
		report, err := api.Install(ctx, dexoar.InstallParams{
			RuntimeID: runtimeID, Line: line, TimeoutMS: (10 * time.Minute).Milliseconds(),
		})
		if err != nil {
			return err
		}
		switch report.Result.Kind {
		case "installed", "already_installed":
			return nil
		case "unsupported":
			return emit(OAREvent{Kind: "manual"})
		default:
			return errors.New("OAR could not install this runtime")
		}
	}

	var emitErr error
	report, err := api.Login(ctx, dexoar.LoginParams{
		RuntimeID: runtimeID, OpenBrowser: false, TimeoutMS: (10 * time.Minute).Milliseconds(),
	}, func(ev dexoar.SessionEvent) {
		if emitErr != nil {
			return
		}
		var wrapper struct {
			Kind  string `json:"kind"`
			Event struct {
				Kind string `json:"kind"`
				URL  string `json:"url"`
				URI  string `json:"verificationUri"`
				Code string `json:"userCode"`
			} `json:"event"`
		}
		if json.Unmarshal(ev.Event, &wrapper) != nil || wrapper.Kind != "login_event" {
			return
		}
		switch event := wrapper.Event; {
		case event.Kind == "auth_url" && validOARAuthURL(event.URL):
			emitErr = emit(OAREvent{Kind: "auth_url", URL: event.URL})
		case event.Kind == "device_code" && validOARAuthURL(event.URI) && oarDeviceCode.MatchString(event.Code):
			emitErr = emit(OAREvent{Kind: "device_code", URL: event.URI, Code: event.Code})
		}
	})
	if emitErr != nil {
		return emitErr
	}
	if err != nil {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return err
	}
	switch report.Result.Kind {
	case "logged_in":
		return nil
	case "manual", "unsupported":
		return emit(OAREvent{Kind: "manual"})
	default:
		return errors.New("OAR could not complete sign-in")
	}
}

func (a *Bots) promptDexOAR(ctx context.Context, b CLIBinding, p CLIPrompt, stream CLIStream, h CLITurnHooks) (answer, failure string) {
	caps, err := a.Catalog.oarCapabilities(ctx, b, p.Request.Target.Model.Provider)
	if err != nil {
		return "", err.Error()
	}
	mode := caps.bridgeMode(b)
	if mode == oarTokenFile && b.remote != nil && !b.remote.Info().HasCapability(outbound.CapCLIMCPFile) {
		if b.project.Remote {
			return "", fmt.Sprintf("Update dex-agent on the CLI Runner to use the Dex MCP bridge for Runner %s.", b.project.RunnerID)
		}
		mode = ""
	}
	if b.project.Remote && mode == "" {
		return "", fmt.Sprintf("This model needs the Dex MCP bridge to work on Runner %s.", b.project.RunnerID)
	}
	api, err := a.Catalog.dexOARAPI(ctx, b.RunnerID)
	if err != nil {
		return "", dexOARUserError(err, b.remote != nil).Error()
	}
	if b.ExternalID != "" {
		if caps.canResume(b.ExternalID) {
			answer, failure = a.runDexOAR(ctx, api, b, p, stream, h, caps, mode)
			if failure != oarResumeRefused {
				return answer, failure
			}
			b.ProcessGroup = 0
		}
		if err := h.ReplaceSession(ctx, b.ExternalID); err != nil {
			return "", "Could not reset the OAR session."
		}
		b.ExternalID, b.InstructionsHash = "", ""
	}
	return a.runDexOAR(ctx, api, b, p, stream, h, caps, mode)
}

func (a *Bots) runDexOAR(ctx context.Context, api *dexoar.API, b CLIBinding, p CLIPrompt, stream CLIStream, h CLITurnHooks, caps oarCapabilities, mode oarBridgeMode) (answer, failure string) {
	dir, cleanup, err := cliTempDir(ctx, b.remote, "dex-oar-")
	if err != nil {
		return "", "Could not create the OAR temporary directory."
	}
	defer cleanup()

	write := func(name string, data []byte) error {
		if b.remote == nil {
			return os.WriteFile(name, data, 0o600)
		}
		return b.remote.Call(ctx, outbound.MethodWrite, &outbound.WriteParams{Path: name, Data: data, Private: true}, nil)
	}

	target := p.Request.Target
	effort := target.ThinkingLevel
	if effort == "off" {
		model := a.Catalog.Models.GetModel(target.Model.Provider, target.Model.ModelID)
		if model == nil || model.ThinkingLevelMap[ai.ThinkingOff] == nil {
			effort = ""
		}
	}

	openParams := dexoar.OpenParams{
		RuntimeID: b.Runtime,
		Cwd:       b.Cwd,
		Model:     target.Model.ModelID,
		Effort:    effort,
		Resume:    b.ExternalID,
	}

	if mode != "" {
		bridge := b.bridge
		server := map[string]any{"name": "dex"}
		switch mode {
		case oarStdio:
			server["command"], server["args"] = bridge.command, []string{cliproc.CLIMCPBridge}
			server["env"] = map[string]string{"DEX_MCP_URL": bridge.url, "DEX_MCP_TOKEN": bridge.token}
		case oarTokenFile:
			tokenPath := path.Join(dir, "token")
			if err := write(tokenPath, []byte(bridge.token)); err != nil {
				return "", "Could not prepare OAR MCP credentials."
			}
			server["command"], server["args"] = bridge.command, []string{cliproc.CLIMCPBridge, "--url", bridge.url, "--token-file", tokenPath}
		case oarHTTP:
			server["type"], server["url"] = "http", bridge.url
			server["headers"] = map[string]string{"Authorization": "Bearer " + bridge.token}
		}
		raw, err := json.Marshal([]map[string]any{server})
		if err != nil {
			return "", "Could not prepare OAR MCP configuration."
		}
		openParams.MCPServers = jsontext.Value(raw)
	}

	if mode == "" {
		p.Request.Text += p.OfflineSuffix
	} else {
		p.Request.Text += p.ToolSuffix
	}
	history := p.History
	if b.ExternalID != "" {
		history = p.Missed
	}
	text := history.Prompt(p.Request)
	instructions := b.cliInstructions(target.Instructions, mode != "")
	nextHash := cliInstructionsHash(instructions)
	var hash string
	if !caps.refuses("appendSystemPrompt") {
		openParams.AppendSystemPrompt = instructions
		if nextHash != b.InstructionsHash {
			hash = nextHash
		}
	} else if nextHash != b.InstructionsHash && !p.Request.slashCommand() {
		header := "[Bot Instructions]"
		if b.InstructionsHash != "" {
			header = "[Updated Bot Instructions]"
		}
		if text == p.Request.Text {
			text = p.Request.inputHeader() + text
		}
		text = header + "\n" + instructions + "\n" + text
		hash = nextHash
	}

	text, rawImages := a.cliPromptContent(text, p.Request, caps.Images)
	images := make([]dexoar.InputImage, 0, len(rawImages))
	for i, img := range rawImages {
		file := path.Join(dir, fmt.Sprintf("image-%d.%s", i+1, strings.TrimPrefix(img.MimeType, "image/")))
		if err := write(file, img.Data); err != nil {
			return "", "Could not prepare OAR input images."
		}
		images = append(images, dexoar.InputImage{Path: file, MediaType: img.MimeType})
	}

	fresh := b.ExternalID == ""
	run := oarRun{stream: stream, hooks: h, inputs: map[string]string{}}
	events := make(chan jsontext.Value, 256)
	doneCh := make(chan struct{})
	defer func() {
		if failure == "" || failure == oarResumeRefused {
			return
		}
		if id := cmp.Or(b.ExternalID, run.rootSession); id != "" {
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			if err := h.ReplaceSession(clean, id); err != nil {
				failure += " Could not reset the OAR session."
			}
		}
	}()

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	limit := cmp.Or(a.config.CLITimeout, cliDefaultTimeout)
	idle := time.AfterFunc(limit, func() { cancel(errCLIIdleLimit) })
	defer idle.Stop()

	res, err := api.OpenSession(ctx, openParams, func(ev dexoar.SessionEvent) {
		idle.Reset(limit)
		select {
		case events <- ev.Event:
		case <-doneCh:
		}
	})
	if err != nil {
		if !fresh && isDexOARResumeRefused(err) {
			return "", oarResumeRefused
		}
		if errors.Is(context.Cause(ctx), errCLIIdleLimit) {
			return "", cliIdleLimitMessage
		}
		if ctx.Err() != nil {
			return "", CLIUnknownOutcome
		}
		return "", oarError("OAR run failed", err.Error(), b)
	}
	defer func() {
		close(doneCh)
		clean, closeCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer closeCancel()
		_ = api.CloseSession(clean, res.HandleID)
	}()

	if fresh && res.SessionID != "" {
		if err := h.SetExternalID(ctx, res.SessionID); err != nil {
			return "", "Could not save the OAR session. Check the project before retrying"
		}
	}
	run.rootSession = res.SessionID
	if hash != "" && h.OnInstructions != nil {
		h.OnInstructions(hash)
	}

	outcome, err := api.Input(ctx, dexoar.InputParams{
		HandleID: res.HandleID,
		Text:     text,
		Mode:     "input",
		Images:   images,
	})
	if err != nil {
		if errors.Is(context.Cause(ctx), errCLIIdleLimit) {
			return "", cliIdleLimitMessage
		}
		if ctx.Err() != nil {
			return "", CLIUnknownOutcome
		}
		return "", oarError("OAR run failed", err.Error(), b)
	}
	if outcome.Kind != "accepted" {
		return "", oarError("OAR run failed", cmp.Or(outcome.Reason, outcome.Code, "Input rejected."), b)
	}

	for !run.finished && run.failed == "" {
		select {
		case raw := <-events:
			var kind struct {
				Kind string `json:"kind"`
			}
			if err := json.Unmarshal(raw, &kind); err != nil {
				failure = "invalid OAR event"
				return "", failure
			}
			if err := run.event(kind.Kind, raw); err != nil {
				failure = "invalid OAR " + kind.Kind + " event"
				return "", failure
			}
			if kind.Kind == "turn_ended" {
				run.finished = run.failed == ""
			}
		case <-ctx.Done():
			if errors.Is(context.Cause(ctx), errCLIIdleLimit) {
				return "", cliIdleLimitMessage
			}
			return "", CLIUnknownOutcome
		}
	}
	if run.failed != "" {
		return "", oarError("OAR run failed", run.failed, b)
	}
	return run.answer.String(), ""
}

func isDexOARResumeRefused(err error) bool {
	rpcErr, ok := errors.AsType[*dexoar.RPCError](err)
	if !ok {
		return false
	}
	switch rpcErr.ErrorName() {
	case "SessionNotFoundError", "SessionUnavailableError", "ResumeCwdError":
		return true
	default:
		return false
	}
}
