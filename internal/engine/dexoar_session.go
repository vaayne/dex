package engine

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
)

const cliSteerKind = "dex.cli.steer"

// ErrSteerUnknown prevents replay after a CLI may have accepted the input.
var ErrSteerUnknown = errors.New("CLI steer outcome is unknown")

// ErrDexOARNoActiveSession reports that no matching warm or active dex-oar session handle exists.
var ErrDexOARNoActiveSession = errors.New("no active dex-oar session")

// ErrDexOARUnsupportedControl reports that the dex-oar runtime does not support the requested control.
var ErrDexOARUnsupportedControl = errors.New("dex-oar runtime does not support this control")

type dexOARFingerprint struct {
	providerID       string
	runnerID         string
	runtime          string
	cwd              string
	externalID       string
	instructionsHash string
	bridgeMode       oarBridgeMode
	bridgeCommand    string
	bridgeURL        string
	bridgeToken      string
}

// CLITask describes an active runtime task reported by dex-oar.
type CLITask struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	Status      string `json:"status"`
	Description string `json:"description,omitempty"`
	Background  bool   `json:"background,omitzero"`
}

// CLILiveState summarizes the live execution phase and active tasks of a dex-oar session.
type CLILiveState struct {
	Running     bool      `json:"running"`
	Phase       string    `json:"phase,omitempty"`
	Tool        string    `json:"tool,omitempty"`
	Tasks       []CLITask `json:"tasks,omitempty"`
	CanStopTask bool      `json:"canStopTask,omitzero"`
}

// CLIRuntimeInfo describes on-demand inspection data for an open dex-oar session handle.
type CLIRuntimeInfo struct {
	Active bool `json:"active"`
	CLILiveState
	CanContextBreakdown bool                     `json:"canContextBreakdown,omitzero"`
	CanResources        bool                     `json:"canResources,omitzero"`
	ContextBreakdown    *dexoar.ContextBreakdown `json:"contextBreakdown,omitempty"`
	Resources           *dexoar.SessionResources `json:"resources,omitempty"`
}

type dexOARHandle struct {
	handleID       string
	sessionID      string
	api            *dexoar.API
	conn           any // comparable *dexoar.Client or *outbound.Client
	fp             dexOARFingerprint
	model          string
	effort         string
	openedCaps     dexoar.OpenedCapabilities
	active         bool
	evictOnRelease bool // Protected by the pool lock.
	independent    bool // Protected by the pool lock.
	mcpReady       bool
	inputMu        sync.Mutex
	idleTimer      *time.Timer
	cleanup        func()
	closeOnce      sync.Once
	closeErr       error

	eventMu sync.Mutex
	onEvent func(dexoar.SessionEvent)

	cleanMu      sync.Mutex
	turnCleanups []func()

	liveMu    sync.Mutex
	phase     string
	phaseTool string
	tasks     map[string]CLITask
	taskOrder []string
}

func (h *dexOARHandle) setPhase(phase, tool string) bool {
	h.liveMu.Lock()
	defer h.liveMu.Unlock()
	if h.phase == phase && h.phaseTool == tool {
		return false
	}
	h.phase = phase
	h.phaseTool = tool
	return true
}

func (h *dexOARHandle) applyTaskEvent(kind string, raw jsontext.Value) bool {
	var ev struct {
		TaskID      string `json:"taskId"`
		TaskType    string `json:"taskType"`
		Description string `json:"description"`
		Status      string `json:"status"`
		Background  *bool  `json:"background"`
		Ambient     bool   `json:"ambient"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil || ev.TaskID == "" {
		return false
	}
	h.liveMu.Lock()
	defer h.liveMu.Unlock()
	switch kind {
	case "task_started":
		if ev.Ambient {
			return false
		}
		if h.tasks == nil {
			h.tasks = make(map[string]CLITask)
		}
		task := CLITask{
			ID:          ev.TaskID,
			Type:        cmp.Or(ev.TaskType, "other"),
			Status:      "running",
			Description: ev.Description,
			Background:  ev.Background != nil && *ev.Background,
		}
		if _, exists := h.tasks[ev.TaskID]; !exists {
			h.taskOrder = append(h.taskOrder, ev.TaskID)
		}
		h.tasks[ev.TaskID] = task
		return true
	case "task_updated":
		task, exists := h.tasks[ev.TaskID]
		if !exists {
			return false
		}
		changed := false
		if ev.Status != "" && ev.Status != task.Status {
			task.Status = ev.Status
			changed = true
		}
		if ev.Description != "" && ev.Description != task.Description {
			task.Description = ev.Description
			changed = true
		}
		if ev.Background != nil && *ev.Background != task.Background {
			task.Background = *ev.Background
			changed = true
		}
		if !changed {
			return false
		}
		if task.Status == "completed" || task.Status == "failed" || task.Status == "stopped" {
			delete(h.tasks, ev.TaskID)
			h.removeTaskOrderLocked(ev.TaskID)
		} else {
			h.tasks[ev.TaskID] = task
		}
		return true
	case "task_ended":
		if _, exists := h.tasks[ev.TaskID]; !exists {
			return false
		}
		delete(h.tasks, ev.TaskID)
		h.removeTaskOrderLocked(ev.TaskID)
		return true
	default:
		return false
	}
}

func (h *dexOARHandle) removeTaskOrderLocked(taskID string) {
	h.taskOrder = slices.DeleteFunc(h.taskOrder, func(id string) bool { return id == taskID })
}

func (h *dexOARHandle) clearTurnState() {
	h.liveMu.Lock()
	h.phase = ""
	h.phaseTool = ""
	h.tasks = nil
	h.taskOrder = nil
	h.liveMu.Unlock()
}

func (h *dexOARHandle) liveSnapshot(running bool) CLILiveState {
	h.liveMu.Lock()
	defer h.liveMu.Unlock()
	state := CLILiveState{
		Running:     running,
		Phase:       h.phase,
		Tool:        h.phaseTool,
		CanStopTask: h.openedCaps.Methods.StopTask,
	}
	if len(h.taskOrder) > 0 {
		state.Tasks = make([]CLITask, 0, len(h.taskOrder))
		for _, id := range h.taskOrder {
			if task, ok := h.tasks[id]; ok {
				state.Tasks = append(state.Tasks, task)
			}
		}
	}
	return state
}

func (h *dexOARHandle) addTurnCleanup(fn func()) {
	if fn == nil {
		return
	}
	h.cleanMu.Lock()
	h.turnCleanups = append(h.turnCleanups, fn)
	h.cleanMu.Unlock()
}

func (h *dexOARHandle) runTurnCleanups() {
	h.cleanMu.Lock()
	fns := h.turnCleanups
	h.turnCleanups = nil
	h.cleanMu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

func (h *dexOARHandle) setEventSink(fn func(dexoar.SessionEvent)) {
	h.eventMu.Lock()
	h.onEvent = fn
	h.eventMu.Unlock()
}

func (h *dexOARHandle) dispatchEvent(ev dexoar.SessionEvent) {
	h.eventMu.Lock()
	fn := h.onEvent
	h.eventMu.Unlock()
	if fn != nil {
		fn(ev)
	}
}

func (h *dexOARHandle) close(ctx context.Context) error {
	if h == nil {
		return nil
	}
	h.closeOnce.Do(func() {
		if h.api != nil && h.handleID != "" {
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			h.closeErr = h.api.CloseSession(clean, h.handleID)
		}
		h.runTurnCleanups()
		if h.cleanup != nil {
			h.cleanup()
		}
	})
	return h.closeErr
}

type dexOARPool struct {
	mu          sync.Mutex
	handles     map[Ref]*dexOARHandle
	closed      bool
	idleTimeout time.Duration
}

func newDexOARPool() *dexOARPool {
	return &dexOARPool{
		handles:     make(map[Ref]*dexOARHandle),
		idleTimeout: defaultDexOARIdleLimit,
	}
}

func (h *dexOARHandle) stopIdleTimer() {
	if h.idleTimer != nil {
		h.idleTimer.Stop()
		h.idleTimer = nil
	}
}

func (p *dexOARPool) acquireForTurn(ctx context.Context, ref Ref, conn any, fp dexOARFingerprint, independent bool) (*dexOARHandle, bool, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, false, nil
	}
	h := p.handles[ref]
	if h != nil && !h.active && h.conn == conn && h.fp == fp {
		h.stopIdleTimer()
		h.active = true
		h.independent = independent
		p.mu.Unlock()
		return h, true, nil
	}
	if h != nil && !h.active {
		h.stopIdleTimer()
		delete(p.handles, ref)
		p.mu.Unlock()
		err := h.close(ctx)
		if errors.Is(err, outbound.ErrOffline) {
			slog.WarnContext(ctx, "close idle OAR session", "provider", h.fp.providerID, "err", err)
			return nil, false, nil
		}
		return nil, false, err
	}
	p.mu.Unlock()
	return nil, false, nil
}

func (p *dexOARPool) registerActive(ctx context.Context, ref Ref, h *dexOARHandle, independent bool) bool {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return false
	}
	old := p.handles[ref]
	if old != nil && old != h {
		old.stopIdleTimer()
	}
	h.active = true
	h.independent = independent
	p.handles[ref] = h
	p.mu.Unlock()
	if old != nil && old != h {
		_ = old.close(ctx)
	}
	return true
}

func (p *dexOARPool) releaseIdle(ctx context.Context, ref Ref, h *dexOARHandle) {
	p.mu.Lock()
	if p.closed || p.handles[ref] != h || h.evictOnRelease {
		if p.handles[ref] == h {
			h.stopIdleTimer()
			delete(p.handles, ref)
		}
		p.mu.Unlock()
		_ = h.close(ctx)
		return
	}
	h.stopIdleTimer()
	h.active = false
	timeout := cmp.Or(p.idleTimeout, defaultDexOARIdleLimit)
	idleCtx := context.WithoutCancel(ctx)
	h.idleTimer = time.AfterFunc(timeout, func() {
		p.evictIfIdle(idleCtx, ref, h)
	})
	p.mu.Unlock()
}

func closeHandles(ctx context.Context, handles []*dexOARHandle) {
	for _, h := range handles {
		_ = h.close(ctx)
	}
}

func (p *dexOARPool) evict(ref Ref, h *dexOARHandle) {
	p.mu.Lock()
	if p.handles[ref] == h {
		h.stopIdleTimer()
		delete(p.handles, ref)
	}
	p.mu.Unlock()
}

func (p *dexOARPool) evictIfIdle(ctx context.Context, ref Ref, target *dexOARHandle) {
	p.mu.Lock()
	if p.handles[ref] != target || target.active {
		p.mu.Unlock()
		return
	}
	delete(p.handles, ref)
	p.mu.Unlock()
	_ = target.close(ctx)
}

func (p *dexOARPool) evictIdle(ctx context.Context, ref Ref) {
	p.mu.Lock()
	h := p.handles[ref]
	if h == nil {
		p.mu.Unlock()
		return
	}
	if h.active {
		// Prevent an in-flight handle from returning to the idle pool after
		// turn_ended without closing it early or affecting a future handle.
		h.evictOnRelease = true
		p.mu.Unlock()
		return
	}
	h.stopIdleTimer()
	delete(p.handles, ref)
	p.mu.Unlock()
	_ = h.close(ctx)
}

func (p *dexOARPool) evictMatching(ctx context.Context, match func(Ref, *dexOARHandle) bool, closePool bool) {
	var stale []*dexOARHandle
	p.mu.Lock()
	if closePool {
		p.closed = true
	}
	for ref, h := range p.handles {
		if !match(ref, h) {
			continue
		}
		h.stopIdleTimer()
		delete(p.handles, ref)
		stale = append(stale, h)
	}
	p.mu.Unlock()
	closeHandles(ctx, stale)
}

func (p *dexOARPool) evictBot(ctx context.Context, botID string) {
	p.evictMatching(ctx, func(ref Ref, h *dexOARHandle) bool {
		return ref.BotID == botID && !h.active
	}, false)
}

func (p *dexOARPool) closeAll(ctx context.Context) {
	p.evictMatching(ctx, func(Ref, *dexOARHandle) bool { return true }, true)
}

func (p *dexOARPool) bridgeToken(ref Ref, command, url string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.handles[ref]
	if h == nil || h.active || !h.mcpReady {
		return ""
	}
	if h.fp.bridgeCommand == command && h.fp.bridgeURL == url && h.fp.bridgeToken != "" {
		return h.fp.bridgeToken
	}
	return ""
}

func (p *dexOARPool) lookup(ref Ref) (handle *dexOARHandle, active bool, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.handles[ref]
	if h == nil {
		return nil, false, false
	}
	return h, h.active, true
}

func (p *dexOARPool) acquireForCompact(ref Ref, conn any, runnerID, runtime, cwd, externalID string) (handle *dexOARHandle, wasActive bool, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, false, false
	}
	h := p.handles[ref]
	if h == nil || h.conn != conn {
		return nil, false, false
	}
	if h.fp.runnerID != runnerID || h.fp.runtime != runtime || h.fp.cwd != cwd || h.fp.externalID != externalID {
		return nil, false, false
	}
	if h.active {
		return h, true, true
	}
	h.stopIdleTimer()
	h.active = true
	return h, false, true
}

func (a *Bots) dexOARPool() *dexOARPool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.dexoarPool == nil {
		a.dexoarPool = newDexOARPool()
	}
	return a.dexoarPool
}

func (a *Bots) existingDexOARPool() *dexOARPool {
	a.mu.Lock()
	pool := a.dexoarPool
	a.mu.Unlock()
	return pool
}

func (a *Bots) dexOARBridgeToken(ref Ref, command, url string) string {
	if pool := a.existingDexOARPool(); pool != nil {
		return pool.bridgeToken(ref, command, url)
	}
	return ""
}

func (a *Bots) evictDexOARSession(ctx context.Context, ref Ref) {
	if pool := a.existingDexOARPool(); pool != nil {
		pool.evictIdle(ctx, ref)
	}
}

func (a *Bots) evictDexOARBot(ctx context.Context, botID string) {
	if pool := a.existingDexOARPool(); pool != nil {
		pool.evictBot(ctx, botID)
	}
}

func (a *Bots) closeDexOARPool(ctx context.Context) {
	if pool := a.existingDexOARPool(); pool != nil {
		pool.closeAll(ctx)
	}
}

func (p *dexOARPool) steerTarget(ref Ref) (*dexOARHandle, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.handles[ref]
	if h == nil || !h.active {
		return nil, ErrDexOARNoActiveSession
	}
	if h.independent {
		return nil, ErrOriginBusy
	}
	// Opening a handle does not mean that the runtime accepted its input.
	h.liveMu.Lock()
	defer h.liveMu.Unlock()
	if h.phase == "" {
		return nil, ErrDexOARNoActiveSession
	}
	return h, nil
}

// SteerDexOARInput stages any attachments and sends a mid-turn steering input
// to the active dex-oar handle matching input.Model.Provider.
func (a *Bots) SteerDexOARInput(ctx context.Context, ref Ref, input Input) (dexoar.ControlOutcome, error) {
	if err := a.checkRef(ctx, ref); err != nil {
		return dexoar.ControlOutcome{}, err
	}
	pool := a.dexOARPool()
	h, err := pool.steerTarget(ref)
	if err != nil {
		return dexoar.ControlOutcome{}, err
	}
	if h.fp.providerID != "" && input.Model.Provider != "" && h.fp.providerID != input.Model.Provider {
		return dexoar.ControlOutcome{}, ErrDexOARNoActiveSession
	}
	if !h.openedCaps.Methods.Steer {
		return dexoar.ControlOutcome{}, ErrDexOARUnsupportedControl
	}
	var text string
	var images []dexoar.InputImage
	if len(input.Attachments) == 0 {
		text = inputText(input, "")
	} else {
		key, err := a.executionKey(ctx, ref)
		if err != nil {
			return dexoar.ControlOutcome{}, err
		}
		envs := a.environments(key)
		if envs == nil {
			return dexoar.ControlOutcome{}, ErrClosed
		}
		target, err := envs.byID(ctx, input.RunnerID)
		if err == nil && envs.status(ctx, input.RunnerID) == "offline" {
			err = errors.Join(runner.ErrUnavailable, outbound.ErrOffline)
		}
		if err != nil {
			return dexoar.ControlOutcome{}, err
		}
		if err := a.stageAttachments(ctx, envs.botID, target.Handle, target.Handle.Workspace(), input.Attachments); err != nil {
			return dexoar.ControlOutcome{}, err
		}
		text = inputText(input, target.Handle.Workspace())
		supportsImages := h.openedCaps.Session.Images || (h.openedCaps.Declared != nil && h.openedCaps.Declared.Images)
		var rawImages []cliImageContent
		text, rawImages = a.cliPromptContent(text, CLIRequest{Attachments: input.Attachments}, supportsImages)
		remote, _ := h.conn.(*outbound.Client)
		var imgCleanup func()
		images, imgCleanup, err = stageDexOARImages(ctx, remote, "dex-oar-steer-img-", rawImages)
		if err != nil {
			return dexoar.ControlOutcome{}, err
		}
		h.addTurnCleanup(imgCleanup)
	}
	h.inputMu.Lock()
	defer h.inputMu.Unlock()
	current, err := pool.steerTarget(ref)
	if err != nil {
		return dexoar.ControlOutcome{}, err
	}
	if current != h {
		return dexoar.ControlOutcome{}, ErrDexOARNoActiveSession
	}
	outcome, err := h.api.Input(ctx, dexoar.InputParams{
		HandleID: h.handleID,
		Text:     text,
		Mode:     "steer",
		InputID:  input.RequestID,
		Images:   images,
	})
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, outbound.ErrUnknown) {
		return outcome, errors.Join(ErrSteerUnknown, err)
	}
	if err == nil && outcome.Kind == "accepted" {
		if err := a.recordCLISteer(ctx, ref, input); err != nil {
			slog.WarnContext(ctx, "record CLI steer", "execution", ref.ID, "reason", err.Error())
		}
	}
	return outcome, err
}

func (a *Bots) recordCLIEntry(ctx context.Context, ref Ref, requestID, kind string, payload any) error {
	conversation, release, err := a.acquireConversation(ctx, ref)
	if err != nil {
		return err
	}
	defer release()
	data, err := durable.ToJSONValue(payload)
	if err != nil {
		return err
	}
	sub, err := conversation.Submit(ctx, durable.SubmissionDraft{
		Type:      durable.SubmissionTypeWrite,
		RequestID: &requestID,
		Entry:     &durable.EntryDraft{Kind: kind, Data: data},
	})
	if err != nil {
		return err
	}
	_, err = sub.Wait(ctx)
	return err
}

func (a *Bots) recordCLISteer(ctx context.Context, ref Ref, input Input) error {
	return a.recordCLIEntry(ctx, ref, input.RequestID, cliSteerKind, inputMetadata{
		RequestID:   input.RequestID,
		Content:     input.Content,
		HasTask:     input.TaskContext != "",
		HasSuffix:   input.ModelSuffix != "",
		Kind:        input.Kind,
		Origin:      input.Origin,
		Source:      input.Source,
		Attachments: input.Attachments,
		Title:       input.Title,
	})
}

// RecordCLICompaction appends a display-only compaction boundary entry after a
// dex-oar manual compaction completes.
func (a *Bots) RecordCLICompaction(ctx context.Context, ref Ref, requestID string) error {
	if ref.ID == 0 {
		return nil
	}
	reqID := "dex.cli.compaction:" + requestID
	if requestID == "" {
		reqID = "dex.cli.compaction:" + uuid.NewV7().String()
	}
	return a.recordCLIEntry(ctx, ref, reqID, compactionNoteKind, compactionNote{})
}

// StopDexOARTask stops one background task within an open dex-oar session handle.
func (a *Bots) StopDexOARTask(ctx context.Context, ref Ref, taskID string) (dexoar.ControlOutcome, error) {
	if err := a.checkRef(ctx, ref); err != nil {
		return dexoar.ControlOutcome{}, err
	}
	h, _, ok := a.dexOARPool().lookup(ref)
	if !ok {
		return dexoar.ControlOutcome{}, ErrDexOARNoActiveSession
	}
	if !h.openedCaps.Methods.StopTask {
		return dexoar.ControlOutcome{}, ErrDexOARUnsupportedControl
	}
	return h.api.StopTask(ctx, dexoar.StopTaskParams{
		HandleID: h.handleID,
		TaskID:   taskID,
	})
}

func (a *Bots) verifyLocalCLIPin(ctx context.Context, b CLIBinding) error {
	pin, err := a.pinCLI(ctx, b.Cwd)
	if err != nil {
		return err
	}
	if pin.Cwd != b.Cwd || (b.HostKey != "" && pin.HostKey != b.HostKey) {
		return errors.New("the original local CLI host, home, or working directory is unavailable")
	}
	return nil
}

// CompactDexOAR runs capability-gated manual compaction on a warm or resumed dex-oar session.
func (a *Bots) CompactDexOAR(ctx context.Context, ref Ref, b CLIBinding, providerID string) (dexoar.ControlOutcome, error) {
	if ref.ID != 0 {
		if err := a.checkRef(ctx, ref); err != nil {
			return dexoar.ControlOutcome{}, err
		}
	}
	caps, err := a.Catalog.oarCapabilities(ctx, b, providerID)
	if err != nil {
		return dexoar.ControlOutcome{}, err
	}
	if !caps.supportsManualCompaction() {
		return dexoar.ControlOutcome{}, ErrDexOARUnsupportedControl
	}
	runnerID := cmp.Or(b.RunnerID, runner.LocalID)
	remote := runnerID != runner.LocalID
	api, conn, err := a.Catalog.dexOARConn(ctx, b.RunnerID)
	if err != nil {
		return dexoar.ControlOutcome{}, dexOARUserError(err, remote)
	}
	timeoutMS := (2 * time.Minute).Milliseconds()

	if ref.ID != 0 {
		pool := a.dexOARPool()
		if h, wasActive, ok := pool.acquireForCompact(ref, conn, runnerID, b.Runtime, b.Cwd, b.ExternalID); ok {
			if wasActive && caps.ManualCompaction.ActiveTurn == "reject" {
				return dexoar.ControlOutcome{}, ErrBusy
			}
			keep := true
			if !wasActive {
				defer func() {
					if keep {
						pool.releaseIdle(ctx, ref, h)
					} else {
						pool.evict(ref, h)
						_ = h.close(ctx)
					}
				}()
			}
			if !h.openedCaps.Methods.Compact {
				return dexoar.ControlOutcome{}, ErrDexOARUnsupportedControl
			}
			outcome, err := api.Compact(ctx, dexoar.CompactParams{HandleID: h.handleID, TimeoutMS: timeoutMS})
			if err != nil {
				keep = false
				return dexoar.ControlOutcome{}, dexOARUserError(err, remote)
			}
			return outcome, nil
		}
	}

	if b.ExternalID == "" || !caps.canResume(b.ExternalID) {
		return dexoar.ControlOutcome{}, ErrDexOARUnsupportedControl
	}
	if !remote {
		if err := a.verifyLocalCLIPin(ctx, b); err != nil {
			return dexoar.ControlOutcome{}, err
		}
	}

	res, err := api.OpenSession(ctx, dexoar.OpenParams{
		RuntimeID: b.Runtime,
		Cwd:       b.Cwd,
		Resume:    b.ExternalID,
	}, nil)
	if err != nil {
		return dexoar.ControlOutcome{}, dexOARUserError(err, remote)
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = api.CloseSession(clean, res.HandleID)
	}()
	if !res.Capabilities.Methods.Compact {
		return dexoar.ControlOutcome{}, ErrDexOARUnsupportedControl
	}
	outcome, err := api.Compact(ctx, dexoar.CompactParams{HandleID: res.HandleID, TimeoutMS: timeoutMS})
	return outcome, dexOARUserError(err, remote)
}

// CLILiveState returns the live phase and active tasks for an active dex-oar session handle,
// or nil when no warm/active handle exists for ref.
func (a *Bots) CLILiveState(ref Ref) *CLILiveState {
	if ref.ID == 0 {
		return nil
	}
	pool := a.existingDexOARPool()
	if pool == nil {
		return nil
	}
	h, active, ok := pool.lookup(ref)
	if !ok {
		return nil
	}
	snap := h.liveSnapshot(active)
	if !active && len(snap.Tasks) == 0 {
		return nil
	}
	return &snap
}

// InspectDexOAR queries on-demand runtime details (status, resources, context breakdown)
// from an open warm or active dex-oar session handle without spawning a new daemon.
func (a *Bots) InspectDexOAR(ctx context.Context, ref Ref) (CLIRuntimeInfo, error) {
	if ref.ID == 0 {
		return CLIRuntimeInfo{}, nil
	}
	if err := a.checkRef(ctx, ref); err != nil {
		return CLIRuntimeInfo{}, err
	}
	pool := a.existingDexOARPool()
	if pool == nil {
		return CLIRuntimeInfo{}, nil
	}
	h, active, ok := pool.lookup(ref)
	if !ok {
		return CLIRuntimeInfo{}, nil
	}
	snap := h.liveSnapshot(active)
	info := CLIRuntimeInfo{
		Active:              true,
		CLILiveState:        snap,
		CanContextBreakdown: h.openedCaps.Methods.ContextBreakdown,
		CanResources:        h.openedCaps.Methods.Resources,
	}

	statusCtx, statusCancel := context.WithTimeout(ctx, 5*time.Second)
	if st, err := h.api.Status(statusCtx, h.handleID); err == nil {
		info.Running = st.Value.Kind == "running"
		if info.Running && st.Value.Phase != nil {
			if st.Value.Phase.Kind == "tool" {
				info.Phase = "tool"
				if st.Value.Phase.Tool != "" {
					info.Tool = strings.TrimPrefix(st.Value.Phase.Tool, cliDexToolPrefix)
				}
			} else if st.Value.Phase.Kind != "" {
				info.Phase = st.Value.Phase.Kind
				info.Tool = ""
			}
		}
	}
	statusCancel()

	if h.openedCaps.Methods.Resources {
		resCtx, resCancel := context.WithTimeout(ctx, 5*time.Second)
		if rs, err := h.api.Resources(resCtx, h.handleID); err == nil {
			info.Resources = rs
		}
		resCancel()
	}

	if h.openedCaps.Methods.ContextBreakdown {
		bdCtx, bdCancel := context.WithTimeout(ctx, 10*time.Second)
		if bd, err := h.api.ContextBreakdown(bdCtx, h.handleID); err == nil {
			info.ContextBreakdown = bd
		}
		bdCancel()
	}

	return info, nil
}

// ForkDexOAR creates a native copy of a saved dex-oar session, optionally cut through one turn anchor.
func (a *Bots) ForkDexOAR(ctx context.Context, b CLIBinding, providerID, through string) (string, error) {
	caps, err := a.Catalog.oarCapabilities(ctx, b, providerID)
	if err != nil {
		return "", err
	}
	if caps.refuses("fork") || !caps.canResume(b.ExternalID) {
		return "", ErrDexOARUnsupportedControl
	}
	runnerID := cmp.Or(b.RunnerID, runner.LocalID)
	remote := runnerID != runner.LocalID
	if !remote {
		if err := a.verifyLocalCLIPin(ctx, b); err != nil {
			return "", err
		}
	}
	api, err := a.Catalog.dexOARAPI(ctx, b.RunnerID)
	if err != nil {
		return "", dexOARUserError(err, remote)
	}
	forkOpt := &dexoar.SessionFork{Through: through}
	res, err := api.OpenSession(ctx, dexoar.OpenParams{
		RuntimeID: b.Runtime,
		Cwd:       b.Cwd,
		Resume:    b.ExternalID,
		Fork:      forkOpt,
	}, nil)
	if err != nil {
		return "", dexOARUserError(err, remote)
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = api.CloseSession(clean, res.HandleID)
	}()
	if res.SessionID == "" || res.SessionID == b.ExternalID {
		return "", errors.New("OAR fork did not return a new session ID")
	}
	return res.SessionID, nil
}
