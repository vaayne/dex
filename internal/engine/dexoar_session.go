package engine

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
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
	handleID     string
	runtimeKey   string
	profileBotID string
	sessionID    string
	api          *dexoar.API
	conn         any // comparable *dexoar.Client or *outbound.Client
	fp           dexOARFingerprint
	model        string
	effort       string
	openedCaps   dexoar.OpenedCapabilities
	independent  bool // Protected by the pool lock.
	mcpReady     bool
	inputMu      sync.Mutex
	idleTimer    *time.Timer
	cleanup      func()
	closeOnce    sync.Once
	closeErr     error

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

// SteerDexOARInput stages any attachments and sends a mid-turn steering input
// to the active dex-oar handle matching input.Model.Provider.
func (a *Bots) SteerDexOARInput(ctx context.Context, ref Ref, input Input) (dexoar.ControlOutcome, error) {
	id, err := a.resolveBusinessIdentity(ctx, ref)
	if err != nil {
		return dexoar.ControlOutcome{}, err
	}
	ref = id.ownerRef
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
		envs := a.environments(id.runtimeKey)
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
	id, err := a.resolveBusinessIdentity(ctx, ref)
	if err != nil {
		return dexoar.ControlOutcome{}, err
	}
	h, _, ok := a.dexOARPool().lookup(id.ownerRef)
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

func redactDexOARText(text string, ids ...string) string {
	for _, id := range ids {
		if id != "" {
			text = strings.ReplaceAll(text, id, "[redacted]")
		}
	}
	return text
}

func redactDexOARError(err error, ids ...string) error {
	if err == nil {
		return nil
	}
	msg := redactDexOARText(err.Error(), ids...)
	if msg == err.Error() {
		return err
	}
	return &privateError{message: msg, cause: err}
}

func shouldCleanLateDexOAROpen(ctx context.Context, err error) bool {
	if err == nil || errors.Is(err, outbound.ErrOffline) || errors.Is(err, dexoar.ErrClosed) {
		return false
	}
	return ctx.Err() != nil || errors.Is(err, outbound.ErrUnknown)
}

func compactDexOARError(err error, remote bool, ids ...string) error {
	if err == nil {
		return nil
	}
	if isDexOARSessionInUse(err) {
		return fmt.Errorf("%w: the CLI thread is currently busy; try again shortly", ErrBusy)
	}
	return redactDexOARError(dexOARUserError(err, remote), ids...)
}

func redactCompactOutcome(outcome dexoar.ControlOutcome, ids ...string) dexoar.ControlOutcome {
	outcome.Reason = redactDexOARText(outcome.Reason, ids...)
	outcome.Code = redactDexOARText(outcome.Code, ids...)
	outcome.Failure = redactDexOARText(outcome.Failure, ids...)
	return outcome
}

// CompactDexOAR runs capability-gated manual compaction on a warm or resumed dex-oar session.
func (a *Bots) CompactDexOAR(ctx context.Context, ref Ref, b CLIBinding, providerID string) (dexoar.ControlOutcome, error) {
	var identity conversationIdentity
	if ref.ID != 0 {
		id, err := a.resolveBusinessIdentity(ctx, ref)
		if err != nil {
			return dexoar.ControlOutcome{}, err
		}
		identity = id
		ref = id.ownerRef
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
		allowActiveTurn := caps.ManualCompaction.ActiveTurn != "reject"
		slot, h, cold, err := pool.acquireForCompact(ctx, ref, conn, runnerID, b.Runtime, b.Cwd, b.ExternalID, allowActiveTurn)
		if err != nil {
			return dexoar.ControlOutcome{}, compactDexOARError(err, remote, b.ExternalID)
		}
		keep := true
		defer func() {
			if closeErr := pool.finishCompact(ctx, ref, slot, keep); closeErr != nil && !isIgnorableDexOARCloseErr(closeErr) {
				slog.WarnContext(ctx, "close compacted OAR session", "err", redactDexOARError(closeErr, b.ExternalID))
			}
		}()

		if cold {
			if b.ExternalID == "" || !caps.canResume(b.ExternalID) {
				return dexoar.ControlOutcome{}, ErrDexOARUnsupportedControl
			}
			if !remote {
				if err := a.verifyLocalCLIPin(ctx, b); err != nil {
					return dexoar.ControlOutcome{}, redactDexOARError(err, b.ExternalID)
				}
			}
			openParams := dexoar.OpenParams{
				HandleID:  uuid.NewV4().String(),
				RuntimeID: b.Runtime,
				Cwd:       b.Cwd,
				Resume:    b.ExternalID,
			}
			res, err := api.OpenSession(ctx, openParams, nil)
			if err != nil {
				if shouldCleanLateDexOAROpen(ctx, err) {
					// Close behind the slot closing barrier so finishCompact waits for
					// the late writer cleanup before releasing slot waiters.
					pool.completeColdCompactOpen(ctx, ref, slot, &dexOARHandle{
						handleID:     openParams.HandleID,
						runtimeKey:   identity.runtimeKey,
						profileBotID: identity.profile,
						api:          api,
						conn:         conn,
						fp:           dexOARFingerprint{externalID: b.ExternalID},
					})
				}
				return dexoar.ControlOutcome{}, compactDexOARError(err, remote, b.ExternalID)
			}
			h = &dexOARHandle{
				handleID:     res.HandleID,
				runtimeKey:   identity.runtimeKey,
				profileBotID: identity.profile,
				sessionID:    res.SessionID,
				api:          api,
				conn:         conn,
				openedCaps:   res.Capabilities,
				fp: dexOARFingerprint{
					providerID: providerID,
					runnerID:   runnerID,
					runtime:    b.Runtime,
					cwd:        b.Cwd,
					externalID: cmp.Or(res.SessionID, b.ExternalID),
				},
			}
			pool.completeColdCompactOpen(ctx, ref, slot, h)
		}

		if !h.openedCaps.Methods.Compact {
			keep = true
			return dexoar.ControlOutcome{}, ErrDexOARUnsupportedControl
		}
		outcome, err := api.Compact(ctx, dexoar.CompactParams{HandleID: h.handleID, TimeoutMS: timeoutMS})
		outcome = redactCompactOutcome(outcome, b.ExternalID, h.fp.externalID)
		if err != nil {
			keep = isDexOARSessionInUse(err)
			return dexoar.ControlOutcome{}, compactDexOARError(err, remote, b.ExternalID, h.fp.externalID)
		}
		return outcome, nil
	}

	if b.ExternalID == "" || !caps.canResume(b.ExternalID) {
		return dexoar.ControlOutcome{}, ErrDexOARUnsupportedControl
	}
	if !remote {
		if err := a.verifyLocalCLIPin(ctx, b); err != nil {
			return dexoar.ControlOutcome{}, redactDexOARError(err, b.ExternalID)
		}
	}

	openParams := dexoar.OpenParams{
		HandleID:  uuid.NewV4().String(),
		RuntimeID: b.Runtime,
		Cwd:       b.Cwd,
		Resume:    b.ExternalID,
	}
	res, err := api.OpenSession(ctx, openParams, nil)
	if err != nil {
		if shouldCleanLateDexOAROpen(ctx, err) {
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = api.CloseSession(clean, openParams.HandleID)
			cancel()
		}
		return dexoar.ControlOutcome{}, compactDexOARError(err, remote, b.ExternalID)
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
	outcome = redactCompactOutcome(outcome, b.ExternalID, res.SessionID)
	if err != nil {
		return dexoar.ControlOutcome{}, compactDexOARError(err, remote, b.ExternalID, res.SessionID)
	}
	return outcome, nil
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
	id, err := a.resolveBusinessIdentity(ctx, ref)
	if err != nil {
		return CLIRuntimeInfo{}, err
	}
	pool := a.existingDexOARPool()
	if pool == nil {
		return CLIRuntimeInfo{}, nil
	}
	h, active, ok := pool.lookup(id.ownerRef)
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
