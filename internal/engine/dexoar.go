package engine

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
)

const defaultDexOARIdleLimit = 5 * time.Minute

type oarCapabilities struct {
	dexoar.DeclaredCapabilities
}

func (c oarCapabilities) refuses(key string) bool { _, ok := c.RefusedSessionOptions[key]; return ok }
func (c oarCapabilities) supportsManualCompaction() bool {
	return c.ManualCompaction != nil && c.ManualCompaction.Kind == "supported"
}

func (c *Catalog) oarCapabilities(ctx context.Context, b CLIBinding, providerID string) (oarCapabilities, error) {
	c.mu.Lock()
	r := c.custom[providerID]
	c.mu.Unlock()
	if r != nil {
		p := r.settings
		if p.API != "oar" || p.Args != b.Runtime || cmp.Or(p.RunnerID, runner.LocalID) != cmp.Or(b.RunnerID, runner.LocalID) {
			return oarCapabilities{}, errors.New("the OAR provider changed before launch")
		}
		if caps := r.oar.Load(); caps != nil {
			return *caps, nil
		}
	}
	return c.dexOARInstallation(ctx, b, r)
}

func (c *Catalog) applyOARModelCapabilities(m *ai.Model, item dexoar.ModelEntry) {
	if item.ContextWindow > 0 {
		m.Capabilities.ContextWindow = item.ContextWindow
	}
	if item.MaxOutputTokens > 0 {
		m.Capabilities.MaxOutputTokens = item.MaxOutputTokens
	}
	if m.Capabilities.ContextWindow > 0 && m.Capabilities.MaxOutputTokens > 0 {
		return
	}
	var candidates []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !slices.Contains(candidates, id) {
			candidates = append(candidates, id)
		}
	}
	providerID := ""
	if item.Provider != nil {
		providerID = strings.TrimSpace(item.Provider.ID)
	}
	if item.ResolvedID != "" {
		if providerID != "" && !strings.Contains(item.ResolvedID, "/") {
			add(providerID + "/" + item.ResolvedID)
		}
		add(item.ResolvedID)
	}
	if providerID != "" && !strings.Contains(item.ID, "/") {
		add(providerID + "/" + item.ID)
	}
	add(item.ID)
	for _, candidate := range candidates {
		if spec, ok := c.lookupKnownModel(candidate); ok {
			if m.Capabilities.ContextWindow <= 0 {
				m.Capabilities.ContextWindow = spec.ContextWindow
			}
			if m.Capabilities.MaxOutputTokens <= 0 {
				m.Capabilities.MaxOutputTokens = spec.MaxOutputTokens
			}
			return
		}
	}
}

func (c *Catalog) buildOARModels(p ProviderSettings, caps oarCapabilities, res *dexoar.ModelsResult, b CLIBinding) ([]*ai.Model, error) {
	if res == nil {
		return nil, errors.New("invalid OAR models report")
	}
	switch res.Kind {
	case "ok":
	case "unauthenticated":
		return nil, errors.New(cliLoginMessage(b.remote != nil))
	default:
		return nil, errors.New(oarError("OAR cannot list models", res.Reason, b))
	}
	models := make([]*ai.Model, 0, len(res.Models))
	for _, item := range res.Models {
		if (len(item.Disabled) > 0 && string(item.Disabled) != "null") || item.ID == "" {
			continue
		}
		m := cliBaseModel(p, item.ID)
		m.DisplayName = cmp.Or(item.DisplayName, item.ID)
		c.applyOARModelCapabilities(m, item)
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
			models = slices.Insert(models, 0, m)
		} else {
			models = append(models, m)
		}
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("OAR reported no enabled models for %s", p.Args)
	}
	return models, nil
}

// SetDexOARConfig overrides the dex-oar daemon launch configuration on the catalog.
func (c *Catalog) SetDexOARConfig(cfg dexoar.Config) {
	c.mu.Lock()
	c.dexoarCfg = cfg
	c.mu.Unlock()
}

// CLICapabilities summarizes runtime controls supported by a probed OAR provider.
type CLICapabilities struct {
	Compact       bool   `json:"compact"`
	CompactReason string `json:"compactReason,omitempty"`
	Steer         bool   `json:"steer"`
	StopTask      bool   `json:"stopTask,omitzero"`
	Fork          bool   `json:"fork,omitzero"`
}

// CachedOARCapabilities reports the probed capabilities of a dex-oar provider,
// or false when the provider is not a probed dex-oar provider.
func (c *Catalog) CachedOARCapabilities(providerID string) (CLICapabilities, bool) {
	c.mu.Lock()
	r := c.custom[providerID]
	c.mu.Unlock()
	if r == nil || r.settings.API != "oar" {
		return CLICapabilities{}, false
	}
	caps := r.oar.Load()
	if caps == nil {
		return CLICapabilities{}, false
	}
	out := CLICapabilities{
		Compact:  caps.supportsManualCompaction(),
		Steer:    caps.Steer,
		StopTask: caps.StopTask,
		Fork:     !caps.refuses("fork"),
	}
	if !out.Compact && caps.ManualCompaction != nil {
		out.CompactReason = caps.ManualCompaction.Reason
	}
	return out, true
}

func (c *Catalog) dexOARSupervisor(ctx context.Context) *dexoar.Supervisor {
	c.mu.Lock()
	if c.dexoarSup != nil {
		sup := c.dexoarSup
		c.mu.Unlock()
		return sup
	}
	needDirs := len(c.dexoarCfg.SearchDirs) == 0
	c.mu.Unlock()

	// Load LoginEnv PATH outside c.mu so slow shell startup cannot block catalog readers.
	var loadedDirs []string
	if needDirs {
		loadedDirs = c.localCLIPath(ctx)
	}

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
		cfg.SearchDirs = loadedDirs
	}
	if len(cfg.Env) == 0 {
		var home string
		if c.hostEnv != nil {
			home = c.hostEnv.home
		}
		cfg.Env = dexoar.DefaultEnv(cfg.SearchDirs, home)
	}
	c.dexoarSup = dexoar.NewSupervisor(cfg)
	return c.dexoarSup
}

func (c *Catalog) dexOARConn(ctx context.Context, runnerID string) (*dexoar.API, any, error) {
	if runnerID != "" && runnerID != runner.LocalID {
		client, err := c.remoteCLILauncher(ctx, runnerID)
		if err != nil {
			return nil, nil, err
		}
		if !client.Info().HasCapability(outbound.CapDexOAR) {
			return nil, nil, outbound.ErrDexOARUnsupported
		}
		return client.DexOAR(), client, nil
	}
	client, err := c.dexOARSupervisor(ctx).Client(ctx)
	if err != nil {
		return nil, nil, err
	}
	return client.API(), client, nil
}

func (c *Catalog) dexOARAPI(ctx context.Context, runnerID string) (*dexoar.API, error) {
	api, _, err := c.dexOARConn(ctx, runnerID)
	return api, err
}

func (c *Catalog) dexOARInstallation(ctx context.Context, b CLIBinding, r *providerRegistration) (oarCapabilities, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	api, err := c.dexOARAPI(ctx, b.RunnerID)
	if err != nil {
		return oarCapabilities{}, dexOARUserError(err, b.remote != nil)
	}
	return c.dexOARInstallationWithAPI(ctx, api, b, r)
}

func (c *Catalog) dexOARInstallationWithAPI(ctx context.Context, api *dexoar.API, b CLIBinding, r *providerRegistration) (oarCapabilities, error) {
	rows, err := api.Installation(ctx, b.Runtime, 15*time.Second)
	if err != nil {
		if ok, userErr := dexOARSetupError(err, b.remote != nil); ok {
			return oarCapabilities{}, userErr
		}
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
	var caps oarCapabilities
	if row.Capabilities != nil {
		caps.DeclaredCapabilities = *row.Capabilities
	}
	if r != nil {
		prev := r.oar.Swap(&caps)
		if prev == nil && c.onDiscoveryDone != nil {
			c.onDiscoveryDone()
		}
	}
	return caps, nil
}

func dexOARSetupError(err error, remote bool) (bool, error) {
	host := "the Dex host"
	if remote {
		host = "the Runner"
	}
	switch {
	case errors.Is(err, dexoar.ErrNodeNotFound):
		return true, &privateError{message: "Node.js 24 or newer is required on " + host + ".", cause: err}
	case errors.Is(err, dexoar.ErrNodeUnsupported):
		return true, &privateError{message: "Upgrade Node.js to version 24 or newer on " + host + ".", cause: err}
	case errors.Is(err, outbound.ErrDexOARUnsupported):
		return true, &privateError{message: "Update dex-agent on the Runner to use OAR.", cause: err}
	default:
		return false, nil
	}
}

func dexOARUserError(err error, remote bool) error {
	if ok, userErr := dexOARSetupError(err, remote); ok {
		return userErr
	}
	return err
}

func (c *Catalog) fetchOARModels(ctx context.Context, p ProviderSettings, r *providerRegistration) ([]*ai.Model, error) {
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
	api, err := c.dexOARAPI(ctx, runnerID)
	if err != nil {
		return nil, dexOARUserError(err, b.remote != nil)
	}
	caps, err := c.dexOARInstallationWithAPI(ctx, api, b, r)
	if err != nil {
		return nil, err
	}
	report, err := api.Models(ctx, b.Runtime, b.Cwd, 30*time.Second)
	if err != nil {
		if ok, userErr := dexOARSetupError(err, b.remote != nil); ok {
			return nil, userErr
		}
		return nil, errors.New(oarError("OAR models failed", err.Error(), b))
	}
	return c.buildOARModels(p, caps, report.Models, b)
}

func (c *Catalog) probeDexOARQuota(ctx context.Context, r *providerRegistration) (CLIQuota, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	runnerID := cmp.Or(r.settings.RunnerID, runner.LocalID)
	api, err := c.dexOARAPI(ctx, runnerID)
	if err != nil {
		return CLIQuota{}, dexOARUserError(err, r.settings.remoteCLI())
	}
	if r.oar.Load() == nil {
		_, _ = c.dexOARInstallationWithAPI(ctx, api, CLIBinding{Command: r.settings.Command, Runtime: r.settings.Args, RunnerID: runnerID}, r)
	}
	report, err := api.AccountUsage(ctx, r.settings.Args, 15*time.Second)
	if err != nil {
		return CLIQuota{}, dexOARUserError(err, r.settings.remoteCLI())
	}
	var u oarAccount
	if len(report.AccountUsage) > 0 {
		if err := json.Unmarshal(report.AccountUsage, &u); err != nil {
			return CLIQuota{}, errors.New("OAR returned an invalid account usage report")
		}
	}
	return parseOARQuota(u, r.settings.remoteCLI())
}

func stageDexOARImages(ctx context.Context, remote *outbound.Client, prefix string, rawImages []cliImageContent) ([]dexoar.InputImage, func(), error) {
	if len(rawImages) == 0 {
		return nil, nil, nil
	}
	imgDir, imgCleanup, err := cliTempDir(ctx, remote, prefix)
	if err != nil {
		return nil, nil, fmt.Errorf("could not create the OAR temporary directory: %w", err)
	}
	images := make([]dexoar.InputImage, 0, len(rawImages))
	for i, img := range rawImages {
		file := path.Join(imgDir, fmt.Sprintf("image-%d.%s", i+1, strings.TrimPrefix(img.MimeType, "image/")))
		if err := writeCLIFile(ctx, remote, file, img.Data); err != nil {
			imgCleanup()
			return nil, nil, fmt.Errorf("could not prepare OAR input images: %w", err)
		}
		images = append(images, dexoar.InputImage{Path: file, MediaType: img.MimeType})
	}
	return images, imgCleanup, nil
}

func (a *Bots) runDexOAR(ctx context.Context, api *dexoar.API, conn any, b CLIBinding, p CLIPrompt, stream CLIStream, h CLITurnHooks, caps oarCapabilities, mode oarBridgeMode) (answer, failure string) {
	effort := a.oarEffort(p.Request.Target)
	text, instructions, hash, fpInstructionsHash := prepareOARPrompt(b, p, caps, mode)

	fp := dexOARFingerprint{
		providerID:       p.Request.Target.Model.Provider,
		runnerID:         cmp.Or(b.RunnerID, runner.LocalID),
		runtime:          b.Runtime,
		cwd:              b.Cwd,
		externalID:       b.ExternalID,
		instructionsHash: fpInstructionsHash,
		bridgeMode:       mode,
	}
	if mode != "" && b.bridge != nil {
		fp.bridgeCommand = b.bridge.command
		fp.bridgeURL = b.bridge.url
		fp.bridgeToken = b.bridge.token
	}

	text, rawImages := a.cliPromptContent(text, p.Request, caps.Images)
	images, imgCleanup, err := stageDexOARImages(ctx, b.remote, "dex-oar-img-", rawImages)
	if err != nil {
		return "", err.Error()
	}
	if imgCleanup != nil {
		defer imgCleanup()
	}

	fresh := b.ExternalID == ""
	run := oarRun{stream: stream, hooks: h, inputs: map[string]string{}}
	events := make(chan dexoar.SessionEvent, 256)
	doneCh := make(chan struct{})
	var quotaRejected, skipReplace bool
	defer func() {
		before := failure
		if !skipReplace {
			replaceOARSessionOnFailure(ctx, h, b, run.rootSession, &failure)
		}
		if quotaRejected && failure == before && h.OnQuotaRejection != nil {
			h.OnQuotaRejection()
		}
	}()

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	limit := cmp.Or(a.config.CLITimeout, cliDefaultTimeout)
	idle := time.AfterFunc(limit, func() { cancel(errCLIIdleLimit) })
	defer idle.Stop()

	sink := func(ev dexoar.SessionEvent) {
		idle.Reset(limit)
		select {
		case events <- ev:
		case <-doneCh:
		}
	}

	independent := strings.HasPrefix(p.Request.Origin, IndependentRequestOrigin)
	ownerRef := p.Request.Ref
	var runtimeKey, profileBotID string
	if p.Request.Ref.ID != 0 {
		ownerRef, runtimeKey, profileBotID, err = a.dexOARPoolIdentity(ctx, p.Request.Ref)
		if err != nil {
			return "", oarError("OAR session is unavailable", redactDexOARText(err.Error(), b.ExternalID), b)
		}
	}
	var pool *dexOARPool
	var slot *dexOARSlot
	var handle *dexOARHandle
	var reused bool
	poolSlotHeld := false
	handleReady := false
	var doneOnce sync.Once
	closeDone := func() { doneOnce.Do(func() { close(doneCh) }) }

	var lateOpenHandle *dexOARHandle
	defer func() {
		if handleReady {
			return
		}
		closeDone()
		if handle != nil {
			handle.setEventSink(nil)
		}
		if pool != nil && slot != nil && poolSlotHeld {
			if lateOpenHandle != nil {
				pool.abortTurnOpen(ctx, ownerRef, slot, lateOpenHandle)
			} else {
				pool.abortTurnOpen(ctx, ownerRef, slot)
			}
		}
		if lateOpenHandle != nil {
			if pool == nil || slot == nil || !poolSlotHeld {
				_ = lateOpenHandle.close(context.WithoutCancel(ctx))
			}
		} else if handle != nil {
			_ = handle.close(ctx)
		}
	}()

	if p.Request.Ref.ID != 0 {
		pool = a.dexOARPool()
		var acquireErr error
		slot, handle, reused, acquireErr = pool.acquireForTurn(ctx, ownerRef, conn, fp, independent)
		if acquireErr != nil {
			return "", oarError("Could not close the previous OAR session", redactDexOARText(acquireErr.Error(), b.ExternalID), b)
		}
		poolSlotHeld = slot != nil
	}
	target := p.Request.Target
	if reused && (target.Model.ModelID != handle.model || effort != handle.effort) {
		configured := false
		if handle.openedCaps.Methods.Configure && (effort != "" || handle.effort == "") {
			cfgParams := dexoar.ConfigureParams{HandleID: handle.handleID}
			if target.Model.ModelID != handle.model {
				cfgParams.Model = target.Model.ModelID
			}
			if effort != handle.effort {
				cfgParams.Effort = effort
			}
			if out, err := api.Configure(ctx, cfgParams); err == nil && out.Kind == "accepted" {
				handle.model = target.Model.ModelID
				handle.effort = effort
				configured = true
			}
		}
		if !configured {
			if err := pool.reopenForTurn(ctx, ownerRef, slot); err != nil {
				return "", oarError("Could not close the previous OAR session", redactDexOARText(err.Error(), b.ExternalID), b)
			}
			handle, reused = nil, false
		}
	}
	if reused && pool != nil && slot != nil {
		pool.finishConfigure(ownerRef, slot)
	}

	if !reused {
		openParams := dexoar.OpenParams{
			HandleID:  uuid.NewV4().String(),
			RuntimeID: b.Runtime,
			Cwd:       b.Cwd,
			Model:     target.Model.ModelID,
			Effort:    effort,
			Resume:    b.ExternalID,
		}
		if !caps.refuses("appendSystemPrompt") {
			openParams.AppendSystemPrompt = instructions
		}
		var sessionCleanup func()
		if mode != "" {
			var sessionDir string
			if mode == oarTokenFile {
				var cleanup func()
				var err error
				sessionDir, cleanup, err = cliTempDir(ctx, b.remote, "dex-oar-")
				if err != nil {
					return "", "Could not create the OAR temporary directory."
				}
				sessionCleanup = cleanup
			}
			raw, err := marshalOARMCPServers(ctx, b, mode, sessionDir)
			if err != nil {
				if sessionCleanup != nil {
					sessionCleanup()
				}
				if mode == oarTokenFile {
					return "", "Could not prepare OAR MCP credentials."
				}
				return "", "Could not prepare OAR MCP configuration."
			}
			openParams.MCPServers = jsontext.Value(raw)
		}

		handle = &dexOARHandle{
			api:          api,
			conn:         conn,
			fp:           fp,
			model:        target.Model.ModelID,
			effort:       effort,
			mcpReady:     mode == "",
			cleanup:      sessionCleanup,
			runtimeKey:   runtimeKey,
			profileBotID: profileBotID,
		}
		handle.setEventSink(sink)

		res, err := api.OpenSession(ctx, openParams, handle.dispatchEvent)
		if err != nil {
			if shouldCleanLateDexOAROpen(ctx, err) {
				// The daemon may still finish OpenSession after ctx cancellation;
				// close the preallocated handle ID under the slot closing barrier.
				handle.handleID = openParams.HandleID
				lateOpenHandle = handle
			}
			// The open RPC can have an unknown result. It carries no input.
			if isDexOARSessionInUse(err) {
				// Another writer owns the thread: never rotate the binding or replay input.
				skipReplace = true
				if h.OnResumeBusy != nil {
					h.OnResumeBusy(ctx)
				}
				return "", "The CLI thread is currently busy; try again shortly."
			}
			if h.OnUnsent != nil && (errors.Is(err, outbound.ErrOffline) || errors.Is(err, outbound.ErrUnknown)) {
				h.OnUnsent()
			}
			closeDone()
			handle.setEventSink(nil)
			if !fresh && isDexOARResumeRefused(err) {
				return "", oarResumeRefused
			}
			if errors.Is(context.Cause(ctx), errCLIIdleLimit) {
				return "", cliIdleLimitMessage
			}
			if ctx.Err() != nil {
				return "", CLIUnknownOutcome
			}
			if ok, userErr := dexOARSetupError(err, b.remote != nil); ok {
				return "", userErr.Error()
			}
			return "", oarError("OAR run failed", redactDexOARText(err.Error(), b.ExternalID), b)
		}
		handle.handleID = res.HandleID
		handle.sessionID = res.SessionID
		handle.openedCaps = res.Capabilities
		if res.SessionID != "" {
			handle.fp.externalID = res.SessionID
		}
		if slot != nil {
			if !pool.completeTurnOpen(ctx, ownerRef, slot, handle, independent) {
				closeDone()
				handle.setEventSink(nil)
				return "", CLIUnknownOutcome
			}
		}
		handleReady = true
	} else {
		handle.setEventSink(sink)
		handleReady = true
	}

	defer func() {
		closeDone()
		handle.setEventSink(nil)
		// Record any accepted steer before the caller commits the assistant reply.
		handle.inputMu.Lock()
		handle.clearTurnState()
		handle.inputMu.Unlock()
		if h.OnLiveChange != nil {
			h.OnLiveChange()
		}
		handle.runTurnCleanups()
		if mode != "" && b.bridge != nil && b.bridge.used != nil && b.bridge.used() {
			handle.mcpReady = true
		}
		keep := failure == "" && run.failed == "" && run.finished && handle.mcpReady
		if !keep && failure == "" && run.failed == "" && run.finished && slot != nil && !handle.mcpReady {
			slog.WarnContext(ctx, "evict OAR session without healthy MCP bridge",
				"provider", target.Model.Provider, "runner", fp.runnerID, "reused", reused)
		}
		if ctx.Err() != nil && !keep {
			abortCtx, abortCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			_, _ = api.Abort(abortCtx, handle.handleID)
			abortCancel()
		}
		var closeErr error
		if slot != nil && pool != nil {
			closeErr = pool.releaseTurn(ctx, ownerRef, slot, handle, keep)
			poolSlotHeld = false
		} else {
			closeErr = handle.close(ctx)
		}
		if closeErr != nil {
			detail := oarError("Could not close the OAR session", redactDexOARText(closeErr.Error(), b.ExternalID, handle.fp.externalID, handle.sessionID), b)
			if quotaRejected {
				quotaRejected = false
				failure += " " + detail
			} else {
				slog.WarnContext(ctx, "close OAR session", "provider", target.Model.Provider, "detail", detail)
			}
		}
	}()

	if fresh && handle.sessionID != "" {
		if err := h.SetExternalID(ctx, handle.sessionID); err != nil {
			return "", "Could not save the OAR session. Check the working directory before retrying"
		}
	}
	run.rootSession = handle.sessionID
	if hash != "" && h.OnInstructions != nil {
		h.OnInstructions(hash)
	}

	// A steer selected for the previous turn must reach the runtime before this input.
	handle.inputMu.Lock()
	if h.BeforeInput != nil {
		if err := h.BeforeInput(ctx); err != nil {
			handle.inputMu.Unlock()
			return "", err.Error()
		}
	}
	outcome, err := api.Input(ctx, dexoar.InputParams{
		HandleID: handle.handleID,
		Text:     text,
		Mode:     "input",
		Images:   images,
	})
	handle.inputMu.Unlock()
	if err != nil {
		if errors.Is(err, outbound.ErrOffline) && h.OnUnsent != nil {
			h.OnUnsent()
		}
		if errors.Is(context.Cause(ctx), errCLIIdleLimit) {
			return "", cliIdleLimitMessage
		}
		if ctx.Err() != nil || errors.Is(err, outbound.ErrUnknown) {
			return "", CLIUnknownOutcome
		}
		return "", oarError("OAR run failed", err.Error(), b)
	}
	if outcome.Kind != "accepted" {
		quotaRejected = ctx.Err() == nil && outcome.Kind == "rejected" && outcome.Code == "runtime_refused" && outcome.Failure == "quota"
		return "", oarError("OAR run failed", cmp.Or(outcome.Reason, outcome.Failure, outcome.Code, "Input rejected."), b)
	}
	if handle.setPhase("waiting_model", "") && h.OnLiveChange != nil {
		h.OnLiveChange()
	}

	for !run.finished && run.failed == "" {
		select {
		case event := <-events:
			if event.Disconnected {
				return "", CLIUnknownOutcome
			}
			raw := event.Event
			var ev struct {
				Kind       string   `json:"kind"`
				SessionID  string   `json:"sessionId"`
				AgentPath  []string `json:"agentPath"`
				Tool       string   `json:"tool"`
				Server     string   `json:"server"`
				ToolName   string   `json:"toolName"`
				ForkAnchor string   `json:"forkAnchor"`
			}
			if err := json.Unmarshal(raw, &ev); err != nil {
				failure = "invalid OAR event"
				return "", failure
			}
			if len(ev.AgentPath) > 0 || (ev.SessionID != "" && run.rootSession != "" && ev.SessionID != run.rootSession) {
				continue
			}
			if err := run.event(ev.Kind, raw); err != nil {
				failure = "invalid OAR " + ev.Kind + " event"
				return "", failure
			}
			var liveChanged bool
			switch ev.Kind {
			case "reasoning":
				liveChanged = handle.setPhase("thinking", "")
			case "text_delta":
				liveChanged = handle.setPhase("responding", "")
			case "compaction_started":
				liveChanged = handle.setPhase("compacting", "")
			case "compaction_ended", "tool_call_ended":
				liveChanged = handle.setPhase("waiting_model", "")
			case "tool_call_started":
				name := ev.Tool
				if ev.Server == "dex" && ev.ToolName != "" {
					name = ev.ToolName
				} else {
					name = strings.TrimPrefix(name, cliDexToolPrefix)
				}
				liveChanged = handle.setPhase("tool", name)
			case "task_started", "task_updated", "task_ended":
				liveChanged = handle.applyTaskEvent(ev.Kind, raw)
			case "turn_ended":
				if ev.ForkAnchor != "" && h.OnForkAnchor != nil {
					h.OnForkAnchor(ev.ForkAnchor)
				}
				run.finished = run.failed == ""
			}
			if liveChanged && h.OnLiveChange != nil {
				h.OnLiveChange()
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
	return run.reply(), ""
}

func isDexOARSessionInUse(err error) bool {
	rpcErr, ok := errors.AsType[*dexoar.RPCError](err)
	if !ok || rpcErr.ErrorName() != "SessionUnavailableError" {
		return false
	}
	if reason := rpcErr.ErrorReason(); reason != "" {
		return reason == "in_use"
	}
	msg := strings.ToLower(rpcErr.Message)
	return strings.Contains(msg, "already has an active writer") || strings.Contains(msg, "already controlled on this connection")
}

func isDexOARResumeRefused(err error) bool {
	if isDexOARSessionInUse(err) {
		return false
	}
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
