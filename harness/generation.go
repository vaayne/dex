package harness

import (
	"context"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/delta"
)

type pendingToolCall struct {
	Assistant durable.EntryID `json:"assistant"`
	CallID    string          `json:"callId"`
	Name      string          `json:"name"`
	Binding   string          `json:"binding,omitempty"`
	Unoffered bool            `json:"unoffered,omitempty"`
}

type generationCheckpoint struct {
	Phase     string            `json:"phase"`
	Attempt   int               `json:"attempt"`
	Round     []durable.TaskID  `json:"round,omitempty"`
	Pending   []pendingToolCall `json:"pending,omitempty"`
	Compacted bool              `json:"compacted,omitempty"`
}

func (h *harness) shouldAutoCompact(settings durable.CompactionPolicy, agent durable.Agent, contextWindow int, messages []ai.Message) bool {
	if !settings.Enabled {
		return false
	}
	if agent.Compaction != nil && agent.Compaction.Enabled != nil && !*agent.Compaction.Enabled {
		return false
	}
	const defaultReserveTokens = 16_384
	reserve := settings.ReserveTokens
	if reserve == 0 {
		reserve = defaultReserveTokens
	}
	if agent.Compaction != nil && agent.Compaction.ReserveTokens != nil {
		reserve = *agent.Compaction.ReserveTokens
	}
	threshold := contextWindow - reserve
	if threshold <= 0 {
		return false
	}
	estimate := ai.EstimateContextTokens(messages)
	return estimate.UsageTokens+estimate.EstimatedTokens > threshold
}

func saveCheckpoint(tx durable.Tx, task *durable.RawTask, checkpoint any) error {
	value, err := durable.ToJSONValue(checkpoint)
	if err != nil {
		return err
	}
	task.State.Checkpoint = &value
	return tx.SaveTask(*task)
}

func (h *harness) generate(ctx context.Context, task durable.RawTask) error {
	c := &conversation{h: h, id: task.ConversationID}
	checkpoint := generationCheckpoint{Phase: "prepare", Attempt: 1}
	if task.State.Checkpoint != nil {
		var err error
		checkpoint, err = durable.FromJSONValue[generationCheckpoint](*task.State.Checkpoint)
		if err != nil {
			return err
		}
	}
	switch checkpoint.Phase {
	case "prepare", "request", "tools":
	default:
		return h.endGeneration(ctx, task, 0, RunInterrupted, "unrecognized generation checkpoint")
	}

	var requestEnv EnvTarget
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		live, err := durable.Snapshot(ctx, h, LiveDoc, c.id)
		if err != nil {
			return err
		}
		if live == nil || live.Run == nil || live.Run.TaskID != task.ID {
			return h.settleTask(ctx, task.ID, durable.TaskOutcome[durable.JSONValue]{Status: durable.OutcomeOrphaned})
		}
		deps, err := h.dependencies(ctx, c.id)
		if err != nil {
			return err
		}
		agent, _, err := h.agentFor(ctx, c.id, deps)
		if err != nil {
			return err
		}
		if checkpoint.Phase == "tools" {
			var addedTools []string
			var terminate bool
			var lastEntry durable.EntryID
			for _, id := range checkpoint.Round {
				settled, err := h.WaitForTask(ctx, id)
				if err != nil {
					return err
				}
				if settled.State.Outcome != nil && settled.State.Outcome.Status == durable.OutcomeCompleted && settled.State.Outcome.Result != nil {
					if outcome, err := durable.FromJSONValue[struct {
						EntryID durable.EntryID      `json:"entryId,omitzero"`
						Control *durable.ToolControl `json:"control,omitempty"`
					}](*settled.State.Outcome.Result); err == nil {
						if outcome.EntryID != 0 {
							lastEntry = outcome.EntryID
						}
						if outcome.Control != nil {
							addedTools = append(addedTools, outcome.Control.AddTools...)
							if outcome.Control.Terminate {
								terminate = true
							}
						}
					}
				}
			}
			if terminate {
				if len(addedTools) > 0 {
					_, _ = h.commit(ctx, func(tx durable.Tx) (any, error) {
						return nil, addModelTools(tx, task.ConversationID, addedTools)
					})
				}
				return h.endGeneration(ctx, task, lastEntry, "", "")
			}
			if len(checkpoint.Pending) > 0 {
				nextCheckpoint, err := h.releaseNextPendingTool(ctx, task, checkpoint, addedTools)
				if err != nil {
					return err
				}
				checkpoint = nextCheckpoint
				continue
			}
			if agent.MaxTurns != nil && live.Run.Turns >= *agent.MaxTurns {
				return h.endGeneration(ctx, task, 0, RunTurnLimit, "")
			}
			if err := h.advanceGeneration(ctx, task, true, addedTools); err != nil {
				return err
			}
			checkpoint = generationCheckpoint{Phase: "prepare", Attempt: 1}
			continue
		}
		if agent.Model == nil || deps.Models == nil {
			return h.endGeneration(ctx, task, 0, RunNoModel, "")
		}
		model := deps.Models.GetModel(agent.Model.Provider, agent.Model.ModelID)
		if model == nil {
			return h.endGeneration(ctx, task, 0, RunNoModel, "")
		}
		view, err := c.generationContext(ctx)
		if err != nil {
			return err
		}
		var lastNonSystem ai.Message
		for _, msg := range slices.Backward(view.Messages) {
			if msg.MessageRole() != "system" {
				lastNonSystem = msg
				break
			}
		}
		if lastNonSystem == nil || (lastNonSystem.MessageRole() != "user" && lastNonSystem.MessageRole() != "toolResult") {
			return h.endGeneration(ctx, task, 0, RunNothingToAnswer, "")
		}
		requestEnv = EnvTarget{ConversationID: c.id, Cwd: agent.Cwd, Read: h}
		request, sysEntry, err := h.makeRequest(ctx, task, agent, requestEnv, view.Messages)
		if err != nil {
			return err
		}
		if !checkpoint.Compacted && model.Capabilities.ContextWindow > 0 && h.shouldAutoCompact(deps.Settings.Compaction, agent, model.Capabilities.ContextWindow, request.Messages) {
			var compactID durable.TaskID
			if _, err := h.commit(ctx, func(tx durable.Tx) (any, error) {
				var err error
				ownerID := task.ID
				compactID, err = CreateCompaction(tx, task.ConversationID, CompactionInput{Reason: durable.CompactionThreshold}, &ownerID)
				return nil, err
			}); err != nil {
				return err
			}
			if _, err := h.WaitForTask(ctx, compactID); err != nil {
				return err
			}
			checkpoint.Compacted = true
			continue
		}
		checkpoint.Phase = "request"
		checkpoint.Attempt = max(1, checkpoint.Attempt)
		if err := h.recordModelAttempt(ctx, task, checkpoint, sysEntry); err != nil {
			return err
		}
		message, err := h.streamGeneration(ctx, task, deps, agent, model, request, checkpoint.Attempt)
		if err != nil {
			return err
		}
		if message == nil {
			return fmt.Errorf("model returned no result")
		}
		if message.StopReason == ai.StopReasonError || message.StopReason == ai.StopReasonAborted {
			if message.StopReason == ai.StopReasonError {
				policy := deps.Settings.Retry
				if policy.Enabled && checkpoint.Attempt <= policy.MaxRetries && isRetryableModelError(message) {
					checkpoint.Attempt++
					if err := h.recordModelAttempt(ctx, task, checkpoint, nil); err != nil {
						return err
					}
					timer, stop := h.timer(time.Duration(policy.BaseDelayMs) * time.Millisecond)
					select {
					case <-ctx.Done():
						stop()
						return ctx.Err()
					case <-timer:
					}
					continue
				}
				_, _ = h.commit(ctx, func(tx durable.Tx) (any, error) {
					if err := RecordUsage(tx, task.ConversationID, UsageModels, message.Provider+"/"+message.Model, message.Usage); err != nil {
						return nil, err
					}
					_, err := tx.AppendEntry(task.ConversationID, durable.EntryDraft{
						Kind: durable.AssistantEntry.Kind, Model: []ai.Message{*message}, ByTaskID: &task.ID,
					})
					return nil, err
				})
			}
			return h.endGeneration(ctx, task, 0, RunModelError, message.ErrorMessage)
		}
		var offered []ai.ToolSchema
		if system := ai.GetCurrentSystemMessage(request.Messages); system != nil {
			offered = system.ToolsAdded
		}
		settled, nextCheckpoint, err := h.commitAssistant(ctx, task, deps, agent, message, offered)
		if err != nil {
			return err
		}
		if settled {
			return nil
		}
		checkpoint = nextCheckpoint
	}
}

func (h *harness) makeRequest(ctx context.Context, task durable.RawTask, agent durable.Agent, target EnvTarget, messages []ai.Message) (ai.Context, *ai.SystemMessage, error) {
	input := durable.PromptInput{ConversationID: task.ConversationID, Agent: agent, Read: h}
	if h.options.Env != nil {
		var err error
		input.Env, err = h.options.Env(ctx, target)
		if err != nil {
			if ctx.Err() != nil {
				return ai.Context{}, nil, err
			}
			if h.options.OnReport != nil {
				h.options.OnReport(durable.Report{Kind: "host", Error: err})
			}
		}
	}
	var tools []ai.ToolSchema
	for _, tool := range agent.Tools {
		tools = append(tools, tool.ToolSchema)
	}
	var sections ai.OrderedSections
	rendered, err := RenderSections(ctx, agent.Sections, input, NewOrderedMap[string](), nil)
	if err != nil {
		return ai.Context{}, nil, err
	}
	for _, key := range rendered.Keys() {
		value, _ := rendered.Get(key)
		sections = append(sections, ai.Section{Name: key, Value: new(value)})
	}
	request := GenerationRequest{Messages: slices.Clone(messages)}
	var sysEntry *ai.SystemMessage
	if len(sections) > 0 || len(tools) > 0 {
		current := ai.GetCurrentSystemMessage(messages)
		if current == nil || !jsonValuesEqual(current.Sections, sections) || !jsonValuesEqual(current.ToolsAdded, tools) {
			var removedTools []ai.ToolReference
			if current != nil {
				desiredTools := make(map[string]bool, len(tools))
				for _, t := range tools {
					desiredTools[t.Name] = true
				}
				for _, prev := range current.ToolsAdded {
					if !desiredTools[prev.Name] {
						removedTools = append(removedTools, ai.ToolReference{Name: prev.Name})
					}
				}
				desiredSections := make(map[string]bool, len(sections))
				for _, s := range sections {
					desiredSections[s.Name] = true
				}
				for _, prev := range current.Sections {
					if !desiredSections[prev.Name] {
						sections = append(sections, ai.Section{Name: prev.Name, Value: nil})
					}
				}
			}
			sysMsg := ai.SystemMessage{Sections: sections, ToolsAdded: tools, ToolsRemoved: removedTools, Timestamp: int64(now())}
			sysEntry = &sysMsg
			request.Messages = append(request.Messages, sysMsg)
		}
	}
	for _, hook := range hooksFor[*GenerationHooks](agent, task.Kind) {
		if hook.BeforeRequest == nil {
			continue
		}
		change, err := hook.BeforeRequest(ctx, request, hookAPI{h, task})
		if err != nil {
			return ai.Context{}, nil, err
		}
		if change != nil {
			request = *change
		}
	}
	return ai.Context{Messages: request.Messages}, sysEntry, nil
}

func jsonValuesEqual(a, b any) bool {
	na, errA := durable.ToJSONValue(a)
	nb, errB := durable.ToJSONValue(b)
	return errA == nil && errB == nil && reflect.DeepEqual(na, nb)
}

func (h *harness) recordModelAttempt(ctx context.Context, task durable.RawTask, checkpoint generationCheckpoint, sysEntry *ai.SystemMessage) error {
	_, err := h.commit(ctx, func(tx durable.Tx) (any, error) {
		current, err := tx.Task(task.ID)
		if err != nil {
			return nil, err
		}
		if current.AbortRequested {
			return nil, context.Canceled
		}
		if sysEntry != nil {
			if _, err := tx.AppendEntry(task.ConversationID, durable.EntryDraft{
				Kind: durable.SystemEntry.Kind, Model: []ai.Message{*sysEntry}, ByTaskID: &task.ID,
			}); err != nil {
				return nil, err
			}
		}
		live, err := durable.TxDoc(tx, LiveDoc, task.ConversationID)
		if err != nil {
			return nil, err
		}
		if err := setObject(live, "generation", LiveGeneration{Attempt: checkpoint.Attempt}); err != nil {
			return nil, err
		}
		return nil, saveCheckpoint(tx, current, checkpoint)
	})
	return err
}

func (h *harness) modelSessionID(id durable.ConversationID) string {
	if h.options.ModelSessionID == nil {
		return ""
	}
	return h.options.ModelSessionID(id)
}

func (h *harness) streamGeneration(ctx context.Context, task durable.RawTask, deps Dependencies, agent durable.Agent, model *ai.Model, request ai.Context, attempt int) (*ai.AssistantMessage, error) {
	settings := deps.Settings
	timeout := settings.Stream.TimeoutMs
	if timeout != nil && *timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*timeout)*time.Millisecond)
		defer cancel()
	}
	stream := deps.Models.StreamSimple(ctx, model, request, ai.StreamOptions{
		SessionID: h.modelSessionID(task.ConversationID),
		Thinking:  ai.ThinkingLevel(agent.ThinkingLevel), Headers: settings.Stream.Headers,
	})
	interval := time.Duration(settings.Progress.PartialIntervalMs * float64(time.Millisecond))
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}
	var changes partialChanges
	var pending *ai.AssistantMessage
	var timer func()
	var timerCh <-chan struct{}
	defer func() {
		if timer != nil {
			timer()
		}
	}()
	events := make(chan ai.StreamEvent)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		defer close(events)
		for event := range stream.Events(ctx) {
			select {
			case events <- event:
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		select {
		case event, ok := <-events:
			if !ok {
				return stream.ResultContext(ctx)
			}
			if event.Type == ai.EventDone || event.Type == ai.EventError {
				return stream.ResultContext(ctx)
			}
			if event.Message == nil || len(event.Message.Content) == 0 {
				continue
			}
			changes.observe(event)
			pending = event.Message
			if timerCh == nil {
				timerCh, timer = h.timer(interval)
			}
		case <-timerCh:
			timerCh, timer = nil, nil
			_, err := h.commit(ctx, func(tx durable.Tx) (any, error) {
				live, err := durable.TxDoc(tx, LiveDoc, task.ConversationID)
				if err != nil {
					return nil, err
				}
				return nil, changes.write(live, attempt, pending)
			}, durable.CommitOptions{Persistence: durable.PersistDeferred})
			pending = nil
			if err == nil {
				changes.adopted()
			} else if ctx.Err() == nil && h.options.OnReport != nil {
				h.options.OnReport(durable.Report{Kind: "host", Error: err})
			}
		}
	}
}

var (
	nonRetryableStatusRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:400|401|403|404|422)(?:[^a-z0-9]|$)`)
	retryableStatusRe    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:408|429|500|502|503|504|520|524|525|529)(?:[^a-z0-9]|$)`)
)

func isRetryableModelError(message *ai.AssistantMessage) bool {
	if message == nil {
		return false
	}
	if message.FailureResponse != nil {
		switch message.FailureResponse.Status {
		case 408, 429, 500, 502, 503, 504, 520, 524, 525, 529:
			return true
		default:
			return false
		}
	}
	lower := strings.ToLower(message.ErrorMessage)
	for _, nonRetryable := range []string{
		"unauthorized", "invalid api key", "authentication", "permission",
		"insufficient_quota", "quota exceeded", "out of budget", "billing",
		"context_length", "prompt is too long",
	} {
		if strings.Contains(lower, nonRetryable) {
			return false
		}
	}
	if nonRetryableStatusRe.MatchString(lower) {
		return false
	}
	if retryableStatusRe.MatchString(lower) {
		return true
	}
	for _, retryable := range []string{
		"rate limit", "rate_limit", "too many requests", "overloaded", "server_busy",
		"temporarily unavailable", "service unavailable", "bad gateway", "gateway timeout",
		"connection reset", "connection refused", "connection closed", "socket hang up",
		"eof", "timeout", "timed out", "temporary", "econnreset", "etimedout",
	} {
		if strings.Contains(lower, retryable) {
			return true
		}
	}
	return false
}

func validateToolCallIDs(message *ai.AssistantMessage) error {
	seen := make(map[string]struct{})
	for _, block := range message.Content {
		call, ok := block.(ai.ToolCall)
		if !ok {
			continue
		}
		if strings.TrimSpace(call.ID) == "" {
			return fmt.Errorf("model returned a tool call for %q with an empty id", call.Name)
		}
		if _, dup := seen[call.ID]; dup {
			return fmt.Errorf("model returned duplicate tool call id %q", call.ID)
		}
		seen[call.ID] = struct{}{}
	}
	return nil
}

func (h *harness) commitLiveRun(ctx context.Context, task durable.RawTask, fn func(durable.Tx, *durable.RawTask, *delta.Object, LiveState) error) error {
	_, err := h.commit(ctx, func(tx durable.Tx) (any, error) {
		current, err := tx.Task(task.ID)
		if err != nil {
			return nil, err
		}
		if current.AbortRequested {
			return nil, context.Canceled
		}
		live, err := durable.TxDoc(tx, LiveDoc, task.ConversationID)
		if err != nil {
			return nil, err
		}
		state, err := durable.DecodeDoc[LiveState](live.Snapshot())
		if err != nil {
			return nil, err
		}
		if state.Run == nil || state.Run.TaskID != task.ID {
			return nil, fmt.Errorf("generation %d no longer owns its conversation", task.ID)
		}
		return nil, fn(tx, current, live, state)
	})
	return err
}

func (h *harness) commitAssistant(ctx context.Context, task durable.RawTask, deps Dependencies, agent durable.Agent, message *ai.AssistantMessage, tools []ai.ToolSchema) (bool, generationCheckpoint, error) {
	// Completions can finish with an explicit stop while returning tool calls.
	// Keep the provider stop reason in history and dispatch through the normal checks.
	reason, _, _ := strings.Cut(message.RawStopReason, ".")
	dispatch := message.StopReason == ai.StopReasonToolUse ||
		message.API == ai.APIOpenAICompletions && message.StopReason == ai.StopReasonStop && (reason == "stop" || reason == "end")
	if dispatch {
		if err := validateToolCallIDs(message); err != nil {
			return true, generationCheckpoint{}, h.endGeneration(ctx, task, 0, RunModelError, err.Error())
		}
	}
	var nextCheckpoint generationCheckpoint
	settled := true
	err := h.commitLiveRun(ctx, task, func(tx durable.Tx, current *durable.RawTask, live *delta.Object, state LiveState) error {
		next, err := prepareBoundary(tx, task.ConversationID, queueModesFromSettings(deps.Settings))
		if err != nil {
			return err
		}
		if err := RecordUsage(tx, task.ConversationID, UsageModels, message.Provider+"/"+message.Model, message.Usage); err != nil {
			return err
		}
		entry, err := tx.AppendEntry(task.ConversationID, durable.EntryDraft{
			Kind: durable.AssistantEntry.Kind, Model: []ai.Message{*message}, ByTaskID: &task.ID,
		})
		if err != nil {
			return err
		}
		var calls []ai.ToolCall
		if dispatch {
			for _, block := range message.Content {
				if call, ok := block.(ai.ToolCall); ok {
					calls = append(calls, call)
				}
			}
		}
		if len(calls) == 0 {
			return h.settleGeneration(tx, current, live, next, state, entry.ID, "", "", deps.Settings.AfterFailedRun)
		}
		registrations := make(map[string]*durable.ToolRegistration, len(agent.Tools))
		for _, t := range agent.Tools {
			registrations[t.Name] = t
		}
		sequential := deps.Settings.ToolExecution == durable.ToolSequential
		if !sequential {
			for _, call := range calls {
				if slices.ContainsFunc(tools, func(tool ai.ToolSchema) bool { return tool.Name == call.Name }) &&
					registrations[call.Name] != nil && registrations[call.Name].ExecutionMode == durable.ToolSequential {
					sequential = true
					break
				}
			}
		}
		var round []durable.TaskID
		var pending []pendingToolCall
		var slots []ToolSlot
		for idx, call := range calls {
			offered := slices.ContainsFunc(tools, func(tool ai.ToolSchema) bool { return tool.Name == call.Name })
			var binding string
			if t := registrations[call.Name]; offered && t != nil {
				binding = t.Binding
			}
			if sequential && idx > 0 {
				pending = append(pending, pendingToolCall{Binding: binding, Assistant: entry.ID, CallID: call.ID, Name: call.Name, Unoffered: !offered})
				slots = append(slots, ToolSlot{CallID: call.ID, Name: call.Name, Status: ToolSlotPending, Unoffered: !offered})
				continue
			}
			id, err := createToolTask(tx, task.ConversationID, task.ID, toolInput{Binding: binding, Kind: "model", Assistant: entry.ID, CallID: call.ID, Unoffered: !offered})
			if err != nil {
				return err
			}
			round = append(round, id)
			slots = append(slots, ToolSlot{CallID: call.ID, Name: call.Name, Status: ToolSlotPending, TaskID: new(id), Unoffered: !offered})
		}
		settled = false
		state.Run.Turns++
		if err := setObject(live, "run", state.Run); err != nil {
			return err
		}
		if err := setObject(live, "tools", slots); err != nil {
			return err
		}
		if err := live.Delete("generation"); err != nil {
			return err
		}
		nextCheckpoint = generationCheckpoint{Phase: "tools", Round: round, Pending: pending, Attempt: 1}
		return saveCheckpoint(tx, current, nextCheckpoint)
	})
	return settled, nextCheckpoint, err
}

func (h *harness) releaseNextPendingTool(ctx context.Context, task durable.RawTask, checkpoint generationCheckpoint, addedTools []string) (generationCheckpoint, error) {
	var nextCheckpoint generationCheckpoint
	err := h.commitLiveRun(ctx, task, func(tx durable.Tx, current *durable.RawTask, live *delta.Object, state LiveState) error {
		if len(addedTools) > 0 {
			if err := addModelTools(tx, task.ConversationID, addedTools); err != nil {
				return err
			}
		}
		nextCall := checkpoint.Pending[0]
		rest := append([]pendingToolCall(nil), checkpoint.Pending[1:]...)
		id, err := createToolTask(tx, task.ConversationID, task.ID, toolInput{
			Binding: nextCall.Binding, Kind: "model", Assistant: nextCall.Assistant, CallID: nextCall.CallID, Unoffered: nextCall.Unoffered,
		})
		if err != nil {
			return err
		}
		for i := range state.Tools {
			if state.Tools[i].CallID == nextCall.CallID && state.Tools[i].TaskID == nil {
				state.Tools[i].TaskID = new(id)
				break
			}
		}
		if err := setObject(live, "tools", state.Tools); err != nil {
			return err
		}
		nextCheckpoint = generationCheckpoint{Phase: "tools", Round: []durable.TaskID{id}, Pending: rest, Attempt: 1}
		return saveCheckpoint(tx, current, nextCheckpoint)
	})
	return nextCheckpoint, err
}

func (h *harness) advanceGeneration(ctx context.Context, task durable.RawTask, boundaryInputs bool, addedTools []string) error {
	deps, err := h.dependencies(ctx, task.ConversationID)
	if err != nil {
		return err
	}
	return h.commitLiveRun(ctx, task, func(tx durable.Tx, current *durable.RawTask, live *delta.Object, state LiveState) error {
		if len(addedTools) > 0 {
			if err := addModelTools(tx, task.ConversationID, addedTools); err != nil {
				return err
			}
		}
		next, err := prepareBoundary(tx, task.ConversationID, queueModesFromSettings(deps.Settings))
		if err != nil {
			return err
		}
		if boundaryInputs {
			if hasResetItems(next) {
				return h.settleGeneration(tx, current, live, next, state, 0, RunReset, "", deps.Settings.AfterFailedRun)
			}
			placed, err := next.apply(tx, false, now())
			if err != nil {
				return err
			}
			state.Run.Inputs = append(state.Run.Inputs, placed.inputs...)
			if err := setObject(live, "run", state.Run); err != nil {
				return err
			}
		}
		if err := live.Delete("tools"); err != nil {
			return err
		}
		return saveCheckpoint(tx, current, generationCheckpoint{Phase: "prepare", Attempt: 1})
	})
}

func hasResetItems(next boundary) bool {
	state, err := durable.DecodeDoc[InboxState](next.inbox.Snapshot())
	return err == nil && hasReset(state.Items)
}

func (h *harness) endGeneration(ctx context.Context, task durable.RawTask, answer durable.EntryID, reason RunFailureReason, detail string) error {
	settings := h.settings()
	if deps, err := h.dependencies(ctx, task.ConversationID); err == nil {
		settings = *deps.Settings
	}
	_, err := h.commit(ctx, func(tx durable.Tx) (any, error) {
		current, err := tx.Task(task.ID)
		if err != nil || current == nil || current.State.Status == durable.TaskTerminal {
			return nil, err
		}
		next, err := prepareBoundary(tx, task.ConversationID, queueModesFromSettings(&settings))
		if err != nil {
			return nil, err
		}
		live, err := durable.TxDoc(tx, LiveDoc, task.ConversationID)
		if err != nil {
			return nil, err
		}
		state, err := durable.DecodeDoc[LiveState](live.Snapshot())
		if err != nil {
			return nil, err
		}
		return nil, h.settleGeneration(tx, current, live, next, state, answer, reason, detail, settings.AfterFailedRun)
	})
	return err
}

func (h *harness) settleGeneration(tx durable.Tx, task *durable.RawTask, live *delta.Object, next boundary, state LiveState, answer durable.EntryID, reason RunFailureReason, detail string, afterFailedRun durable.AfterFailedRun) error {
	outcome := durable.TaskOutcome[durable.JSONValue]{Status: durable.OutcomeCompleted}
	if state.Run == nil || state.Run.TaskID != task.ID {
		outcome.Status = durable.OutcomeOrphaned
		return finishTask(tx, task, outcome)
	}
	for _, id := range state.Run.Inputs {
		settlement := durable.SubmissionSettlement{Status: durable.SubmissionDone, Answer: answer}
		if reason != "" {
			settlement.Status, settlement.Reason = durable.SubmissionUnanswered, string(reason)
			if detail != "" {
				settlement.Detail = durable.JSONObject{"message": detail}
			}
		}
		if err := tx.SettleSubmission(id, settlement); err != nil {
			return err
		}
	}
	for _, key := range []string{"run", "generation", "tools", "nestedTools", "runFailure"} {
		if err := live.Delete(key); err != nil {
			return err
		}
	}
	if reason != "" {
		failure := RunFailure{TaskID: task.ID, Inputs: state.Run.Inputs, Reason: reason, First: state.Run.First}
		if detail != "" {
			failure.Detail = &detail
			outcome.Error = &durable.TaskOutcomeError{Message: detail}
		}
		outcome.Status, outcome.Reason = durable.OutcomeFailed, new(string(reason))
		if reason == RunAborted {
			outcome.Status = durable.OutcomeAborted
		}
		if err := setObject(live, "runFailure", failure); err != nil {
			return err
		}
	}
	if err := finishTask(tx, task, outcome); err != nil {
		return err
	}
	if reason != RunAborted && (reason == "" || reason == RunReset || afterFailedRun == durable.AfterFailedRunContinue) {
		placed, err := next.apply(tx, true, now())
		if err != nil {
			return err
		}
		if len(placed.inputs) > 0 {
			return startRun(tx, task.ConversationID, live, placed, reason != "")
		}
	}
	if reason != "" && afterFailedRun == durable.AfterFailedRunWithdraw {
		return WithdrawQueuedInputsFor(tx, task.ConversationID, string(reason))
	}
	return nil
}
