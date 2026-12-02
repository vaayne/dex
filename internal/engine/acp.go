package engine

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
)

const acpExtensionName = "dex-local-acp"

// ErrAcpQueueFull means a follow-up already occupies the ACP queue slot.
var ErrAcpQueueFull = errors.New("the ACP follow-up slot is occupied")

func acpChange(model ModelRef) harness.AgentChange {
	return harness.AgentChange{
		Model:        harness.SetTo(durable.ModelRef{Provider: model.Provider, ModelId: model.ModelID}),
		Instructions: harness.Cleared[string](),
		Extensions:   harness.SetTo(harness.ExtensionChange{List: []*Extension{{Name: acpExtensionName}}}),
		Compaction:   harness.SetTo(durable.CompactionSettings{Enabled: new(false)}),
	}
}

func (a *Bots) acpExtension(botID string) *Extension {
	return &Extension{Name: acpExtensionName, Hooks: []durable.HookRegistration{
		harness.Hook(harness.GenerationTask, &harness.GenerationHooks{
			BeforeRequest: func(ctx context.Context, _ harness.GenerationRequest, api harness.HookApi) (*harness.GenerationRequest, error) {
				id := api.ConversationId()
				agent, err := durable.Snapshot(ctx, api, harness.AgentDoc, id)
				if err != nil {
					return nil, err
				}
				// A deleted or replaced provider must not send this session to an LLM.
				if agent == nil || agent.Model == nil || !a.Catalog.IsACP(agent.Model.Provider) {
					return nil, errors.New("the ACP provider is unavailable")
				}
				// PiG passes this request-only message to StreamSimple without serializing it.
				// Keep the ticket in the request, so a skipped stream leaves no state to clean up.
				ticket := &acpTicket{
					owner: a, ref: Ref{BotID: botID, ID: int64(id)}, requestID: acpRequestID(ctx, api),
					model:  ModelRef{Provider: agent.Model.Provider, ModelID: agent.Model.ModelId},
					taskID: api.TaskId(),
				}
				return &harness.GenerationRequest{Messages: []ai.Message{ticket}}, nil
			},
		}),
	}}
}

func acpRequestID(ctx context.Context, api harness.HookApi) string {
	live, err := durable.Snapshot(ctx, api, harness.LiveDoc, api.ConversationId())
	if err != nil || live == nil || live.Run == nil || live.Run.TaskId != api.TaskId() || len(live.Run.Inputs) != 1 || live.Run.First == nil {
		return ""
	}
	entry, err := api.Entry(ctx, *live.Run.First)
	if err != nil || entry == nil || entry.Kind != "dex.user" {
		return ""
	}
	return metadata(entry.Data).RequestID
}

type acpTicket struct {
	ai.UserMessage
	owner     *Bots
	ref       Ref
	requestID string
	model     ModelRef
	taskID    durable.TaskId
	used      atomic.Bool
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
	if !isAcpModel(model) || ticket == nil || ticket.owner != a || ticket.ref.BotID != botID ||
		ticket.model.Provider != model.ProviderID() || ticket.model.ModelID != model.ID ||
		ticket.requestID == "" || a.config.AcpTurn == nil || !ticket.used.CompareAndSwap(false, true) {
		return rejectAcpRequest(model)
	}
	response := newAcpResponse(model)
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
		answer, failure := a.config.AcpTurn(ctx, ticket.ref, ticket.requestID, AcpStream{
			OnText:     func(delta string) { response.chunk(delta, false) },
			OnThinking: func(delta string) { response.chunk(delta, true) },
			OnTool:     func(update AcpToolUpdate) { response.tool(ticket.taskID, update) },
			OnRevision: func() { response.revised = true },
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
	revised  bool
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
	if r.revised {
		// A live prefix can be stale. Do not commit it as a transcript answer.
		r.msg.Content = slices.DeleteFunc(r.msg.Content, func(block ai.AssistantContentBlock) bool {
			_, text := block.(ai.TextContent)
			_, thought := block.(ai.ThinkingContent)
			return text || thought
		})
	}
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
