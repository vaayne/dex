package engine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
	"github.com/recally-io/dex/internal/runner"
)

const acpExtensionName = "dex-local-acp"

// ErrAcpQueueFull means a follow-up already occupies the ACP queue slot.
var ErrAcpQueueFull = errors.New("the ACP follow-up slot is occupied")

// ErrAcpTargetBusy means that changing the execution target must wait for native work to settle.
var ErrAcpTargetBusy = errors.New("the session is still using another execution target")

// AcpTarget is the configuration saved with an ACP input at native admission.
type AcpTarget struct {
	Model         ModelRef `json:"model"`
	RunnerID      string   `json:"runnerId"`
	Cwd           string   `json:"cwd"`
	ThinkingLevel string   `json:"thinkingLevel"`
	Mode          string   `json:"mode"`
}

// AcpRequest identifies one placed input and its generation task.
type AcpRequest struct {
	Ref                                    Ref
	RequestID                              string
	TaskID                                 int64
	InputID                                int64
	Target                                 *AcpTarget
	Cwd, EntryKind                         string
	Text, SystemPrompt, InstructionsDigest string
	SystemUpdates                          string
	tools                                  map[string]acpMCPTool
}

func hasAcpExtension(agent *harness.AgentState) bool {
	if agent == nil {
		return false
	}
	selected := agent.Extensions
	return selected != nil && (slices.Contains(selected.Names, acpExtensionName) || slices.Contains(selected.Add, acpExtensionName))
}

func acpChange(model ModelRef) harness.AgentChange {
	return harness.AgentChange{
		Model:        harness.SetTo(durable.ModelRef{Provider: model.Provider, ModelId: model.ModelID}),
		Instructions: harness.Cleared[string](),
		Extensions:   harness.SetTo(harness.ExtensionChange{List: []*Extension{{Name: acpExtensionName}}}),
		Compaction:   harness.SetTo(durable.CompactionSettings{Enabled: new(false)}),
	}
}

// AcpDexModeUnsupported is the user-facing failure for unsupported ACP execution targets.
const AcpDexModeUnsupported = "This ACP target is not supported in Dex mode."

func (a *Bots) configureAcpInput(ctx context.Context, ref Ref, conv harness.Conversation, input Input, agent *harness.AgentState, busy bool) error {
	if input.RunnerID != runner.LocalID {
		return fmt.Errorf("%w: remote Runners are not supported in Dex mode; use the local Runner", ErrInvalidInput)
	}
	pin, err := a.PinAcpTurn(ctx, ref.BotID, input.Cwd)
	if err != nil {
		return err
	}
	a.mu.Lock()
	resource := a.resources[ref.BotID]
	a.mu.Unlock()
	if resource == nil {
		return ErrClosed
	}
	env, err := resource.envs.byID(ctx, runner.LocalID)
	if err != nil {
		return err
	}
	input.Cwd = pin.Cwd
	input.Instructions = env.Files.instructionsContext(ctx, pin.Cwd, input.Instructions)
	var edit ExtensionEdit
	if a.config.InputExtensions != nil {
		edit = a.config.InputExtensions(input)
	}
	extensions, names := resource.acp.extensions(edit)
	if busy {
		// An input can use the native follow-up slot only if it can render
		// with the active turn's configuration. The business queue holds
		// other inputs until this configuration can be replaced safely.
		if agent.Cwd != nil && *agent.Cwd == pin.Cwd &&
			*cmp.Or(agent.Instructions, new("")) == input.Instructions && slices.Equal(agent.Extensions.Names, names) {
			return nil
		}
		if input.WhenBusy == "reject" {
			return ErrBusy
		}
		return ErrAcpQueueFull
	}
	change := botChange(input.Options)
	change.Extensions = harness.SetTo(harness.ExtensionChange{List: extensions})
	change.Compaction = harness.SetTo(durable.CompactionSettings{Enabled: new(false)})
	return conv.Configure(ctx, change)
}

const acpToolInstructions = "Use Bash, Read, Edit, and Write for shell and file work. Dex instructions call these tools bash, read, edit, and write. " +
	"Dex tools are named mcp__dex__<tool>. For delegation, use mcp__dex__session_*. For background work, use mcp__dex__process_start. " +
	"Its default cwd is the turn's frozen project. An explicit cwd follows the native tool's path rules. " +
	"For session reminders or checks, use mcp__dex__monitor_set. For routines, use mcp__dex__automation_*. " +
	"Do not set run_in_background in Bash. The CLI process ends with the turn. " +
	"Use only the tools listed for this turn."

func (a *Bots) acpExtension(botID string, catalog *acpCatalog) *Extension {
	return &Extension{Name: acpExtensionName, Hooks: []durable.HookRegistration{
		harness.Hook(harness.GenerationTask, &harness.GenerationHooks{
			BeforeRequest: func(ctx context.Context, frozen harness.GenerationRequest, api harness.HookApi) (*harness.GenerationRequest, error) {
				// A hook error does not stop PiG from streaming. Always replace the
				// request, even when StreamSimple must reject an invalid ticket.
				ticket := &acpTicket{owner: a}
				replacement := &harness.GenerationRequest{Messages: []ai.Message{ticket}}
				id := api.ConversationId()
				agent, err := durable.Snapshot(ctx, api, harness.AgentDoc, id)
				if err != nil || agent == nil || agent.Model == nil || agent.Cwd == nil || !a.Catalog.IsACP(agent.Model.Provider) {
					return replacement, nil //nolint:nilerr // PiG discards the replacement when the hook returns an error.
				}
				request, err := a.acpInput(ctx, botID, api)
				if err != nil || request.Target == nil {
					return replacement, nil //nolint:nilerr // PiG discards the replacement when the hook returns an error.
				}
				request.Ref = Ref{BotID: botID, ID: int64(id)}
				request.Cwd = *agent.Cwd
				request.SystemPrompt = ai.GetCurrentSystemPrompt(frozen.Messages) + "\n\n" + acpToolInstructions
				instructions := ""
				if agent.Instructions != nil {
					instructions = *agent.Instructions
				}
				request.InstructionsDigest = fmt.Sprintf("dex-mode-v1:%x", sha256.Sum256([]byte(instructions)))
				request.SystemUpdates = acpSystemUpdates(frozen.Messages)
				request.tools = catalog.requestTools(agent, frozen.Messages)
				ticket.request = request
				ticket.routing = ModelRef{Provider: agent.Model.Provider, ModelID: agent.Model.ModelId}
				return replacement, nil
			},
		}),
	}}
}

func (a *Bots) acpInput(ctx context.Context, botID string, api harness.HookApi) (AcpRequest, error) {
	id := api.ConversationId()
	live, err := durable.Snapshot(ctx, api, harness.LiveDoc, id)
	if err != nil || live == nil || live.Run == nil || live.Run.TaskId != api.TaskId() || len(live.Run.Inputs) != 1 {
		return AcpRequest{}, err
	}
	a.mu.Lock()
	resource := a.resources[botID]
	a.mu.Unlock()
	if resource == nil {
		return AcpRequest{}, ErrClosed
	}
	// Run.First can be a context write that precedes the placed input.
	sub, err := resource.store.Submission(ctx, live.Run.Inputs[0])
	if err != nil || sub == nil || sub.ConversationId != id || sub.Entry == nil || sub.RequestId == nil || *sub.RequestId == "" {
		return AcpRequest{}, err
	}
	entry, err := api.Entry(ctx, *sub.Entry)
	if err != nil || entry == nil || entry.ConversationId != id || !isDexInputEntry(entry.Kind) {
		return AcpRequest{}, err
	}
	m := metadata(entry.Data)
	if m.ACP == nil || m.RequestID != *sub.RequestId {
		return AcpRequest{}, nil
	}
	for _, message := range entry.Model {
		if input, ok := message.(ai.UserMessage); ok {
			return AcpRequest{RequestID: m.RequestID, InputID: int64(entry.Id), TaskID: int64(api.TaskId()), Target: m.ACP, EntryKind: entry.Kind, Text: userText(input.Content)}, nil
		}
	}
	return AcpRequest{}, nil
}

// Continuity checks that the last answer is also the CLI's confirmed answer.
// Updates are used only when that check permits a resume without handoff.
func acpSystemUpdates(messages []ai.Message) string {
	var updates []string
	for _, message := range slices.Backward(messages) {
		switch m := message.(type) {
		case ai.AssistantMessage:
			slices.Reverse(updates)
			return strings.Join(updates, "\n\n")
		case ai.SystemMessage:
			if text := ai.RenderSystemMessageUpdate(m); text != "" {
				updates = append(updates, text)
			}
		}
	}
	return ""
}

type acpTicket struct {
	ai.UserMessage
	owner   *Bots
	request AcpRequest
	routing ModelRef
	used    atomic.Bool
}

func isAcpModel(model *ai.Model) bool {
	return model != nil && model.ProviderMeta.API == "acp"
}

func rejectAcpRequest(model *ai.Model) *ai.AssistantMessageEventStream {
	response := newAcpResponse(model)
	response.finish("No eligible ACP input was found.")
	return response.stream
}

func (a *Bots) streamAcp(ctx context.Context, botID string, model *ai.Model, ticket *acpTicket) *ai.AssistantMessageEventStream {
	if !isAcpModel(model) || ticket == nil || ticket.owner != a || ticket.request.Ref.BotID != botID ||
		ticket.routing != (ModelRef{Provider: model.ProviderID(), ModelID: model.ID}) || ticket.request.TaskID == 0 ||
		ticket.request.RequestID == "" || a.config.AcpTurn == nil || !ticket.used.CompareAndSwap(false, true) {
		return rejectAcpRequest(model)
	}
	// While a provider is busy, the agent's model keeps routing its requests to ACP.
	// Each admitted input can select a different model of that same provider.
	if target := ticket.request.Target; target != nil {
		if target.Model.Provider != model.ProviderID() || target.Model.ModelID == "" {
			return rejectAcpRequest(model)
		}
	}
	response := newAcpResponse(model)
	if target := ticket.request.Target; target != nil {
		response.msg.Model = target.Model.ModelID
	}
	a.Catalog.mu.Lock()
	defer a.Catalog.mu.Unlock()
	if a.Catalog.closed || ctx.Err() != nil {
		response.finish("The ACP request ended before Dex sent a prompt.")
		return response.stream
	}
	// PiG cancels the stream context on Stop and shutdown. Catalog.Close joins
	// this work so process cleanup and the final receipt can still use storage.
	a.Catalog.work.Go(func() {
		_ = response.stream.Push(ai.StartEvent{Partial: &response.msg})
		answer, failure := a.config.AcpTurn(ctx, ticket.request, AcpStream{
			OnText:     func(delta string) { response.chunk(delta, false) },
			OnThinking: func(delta string) { response.chunk(delta, true) },
			OnTool:     func(update AcpToolUpdate) { response.tool(durable.TaskId(ticket.request.TaskID), update) },
		})
		// An existing receipt can supply a confirmed answer without any deltas.
		if failure == "" && answer != "" && !response.hasText {
			response.chunk(answer, false)
		}
		response.finish(failure)
	})
	return response.stream
}

const acpToolNamespace = "dex.acp_tool"

type acpResponse struct {
	stream   *ai.AssistantMessageEventStream
	msg      ai.AssistantMessage
	open     int
	thinking bool
	text     strings.Builder
	hasText  bool
	tools    map[string]int
}

func newAcpResponse(model *ai.Model) *acpResponse {
	r := &acpResponse{
		stream: ai.NewAssistantMessageEventStream(), open: -1, tools: map[string]int{},
		msg: ai.AssistantMessage{API: "acp", StopReason: ai.StopReasonPending,
			Timestamp: time.Now().UnixMilli(), Content: []ai.AssistantContentBlock{}},
	}
	if model != nil {
		r.msg.Provider, r.msg.Model = model.ProviderID(), model.ID
	}
	return r
}

func (r *acpResponse) chunk(delta string, thinking bool) {
	if delta == "" {
		return
	}
	if r.open >= 0 && r.thinking != thinking {
		r.endBlock()
	}
	if r.open < 0 {
		r.open, r.thinking = len(r.msg.Content), thinking
		if thinking {
			r.msg.Content = append(r.msg.Content, ai.ThinkingContent{})
			_ = r.stream.Push(ai.ThinkingStartEvent{ContentIndex: r.open, Partial: &r.msg})
		} else {
			r.msg.Content = append(r.msg.Content, ai.TextContent{})
			_ = r.stream.Push(ai.TextStartEvent{ContentIndex: r.open, Partial: &r.msg})
		}
	}
	r.text.WriteString(delta)
	if thinking {
		r.msg.Content[r.open] = ai.ThinkingContent{Thinking: r.text.String()}
		_ = r.stream.Push(ai.ThinkingDeltaEvent{ContentIndex: r.open, Delta: delta, Partial: &r.msg})
	} else {
		r.hasText = true
		r.msg.Content[r.open] = ai.TextContent{Text: r.text.String()}
		_ = r.stream.Push(ai.TextDeltaEvent{ContentIndex: r.open, Delta: delta, Partial: &r.msg})
	}
}

func (r *acpResponse) endBlock() {
	if r.open < 0 {
		return
	}
	if r.thinking {
		_ = r.stream.Push(ai.ThinkingEndEvent{ContentIndex: r.open, Content: r.text.String(), Partial: &r.msg})
	} else {
		_ = r.stream.Push(ai.TextEndEvent{ContentIndex: r.open, Content: r.text.String(), Partial: &r.msg})
	}
	r.open = -1
	r.text.Reset()
}

func (r *acpResponse) tool(taskID durable.TaskId, update AcpToolUpdate) {
	index, exists := r.tools[update.ID]
	call := ai.ToolCall{ID: "acp:" + strconv.FormatInt(int64(taskID), 10) + ":" + update.ID, Namespace: acpToolNamespace}
	if exists {
		call = r.msg.Content[index].(ai.ToolCall) //nolint:forcetypeassert // The tool index contains only ToolCall blocks.
	} else {
		r.endBlock()
		index = len(r.msg.Content)
		r.tools[update.ID] = index
		r.msg.Content = append(r.msg.Content, call)
	}
	args := maps.Clone(call.Arguments)
	if args == nil {
		args = ai.JsonObject{}
	}
	if update.Kind != "" {
		args["kind"] = update.Kind
	}
	if update.Title != "" {
		args["title"] = update.Title
	}
	if update.Name != "" {
		args["name"] = update.Name
	}
	if update.Status != "" {
		args["status"] = update.Status
	}
	if update.Input != nil {
		args["input"] = update.Input
	}
	if update.Output != nil {
		args["output"] = *update.Output
	}
	call.Arguments = args
	title, _ := args["title"].(string)
	name, _ := args["name"].(string)
	kind, _ := args["kind"].(string)
	// The prefix keeps CLI labels out of the UI's Dex tool special cases.
	call.Name = "ACP: " + cmp.Or(title, name, kind, "tool")
	r.msg.Content[index] = call
	// ACP sends whole tool fields, not JSON argument deltas. PiG assigns the
	// complete block from ToolCallEndEvent, including on subsequent updates.
	_ = r.stream.Push(ai.ToolCallEndEvent{ContentIndex: index, ToolCall: call, Partial: &r.msg})
}

func (r *acpResponse) finish(failure string) {
	r.endBlock()
	// PiG starts a tool round only for StopReasonToolUse. These blocks are
	// records of calls owned by the CLI, never requests for Dex to run them.
	if failure != "" {
		r.msg.StopReason, r.msg.ErrorMessage = ai.StopReasonError, failure
		_ = r.stream.Push(ai.ErrorEvent{Reason: r.msg.StopReason, Error: &r.msg})
	} else {
		r.msg.StopReason = ai.StopReasonStop
		_ = r.stream.Push(ai.DoneEvent{Reason: r.msg.StopReason, Message: &r.msg})
	}
	r.stream.End(&r.msg)
}
