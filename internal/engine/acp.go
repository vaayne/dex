package engine

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
)

const acpExtensionName = "dex-local-acp"
const stopResumePrefix = "dex:stop:resume:"

// ErrAcpQueueFull means a follow-up already occupies the ACP queue slot.
var ErrAcpQueueFull = errors.New("the ACP follow-up slot is occupied")

// ErrAcpTargetBusy means that changing the execution target must wait for native work to settle.
var ErrAcpTargetBusy = errors.New("the session is still using another execution target")

// AcpTarget is the configuration saved with an ACP input at native admission.
type AcpTarget struct {
	CliRunnerID   string   `json:"cliRunnerId,omitempty"` // Older inputs use RunnerID for both locations.
	Model         ModelRef `json:"model"`
	RunnerID      string   `json:"runnerId"`
	Cwd           string   `json:"cwd"`
	ThinkingLevel string   `json:"thinkingLevel"`
	Mode          string   `json:"mode,omitempty"`
	Instructions  string   `json:"instructions,omitempty"`
}

// AcpRequest identifies one placed input and its generation task.
type AcpRequest struct {
	Ref         Ref
	RequestID   string
	TaskID      int64
	InputID     int64
	Target      *AcpTarget
	EntryKind   string
	Text        string
	Attachments []Attachment
}

func hasAcpExtension(agent *harness.AgentState) bool {
	if agent == nil {
		return false
	}
	selected := agent.Extensions
	return selected != nil && selected.Exact && len(selected.Names) == 1 && selected.Names[0] == acpExtensionName
}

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
				if agent == nil || agent.Model == nil || !a.Catalog.IsCLI(agent.Model.Provider) {
					return nil, errors.New("the ACP provider is unavailable")
				}
				// PiG passes this request-only message to StreamSimple without serializing it.
				// Keep the ticket in the request, so a skipped stream leaves no state to clean up.
				request, err := a.acpInput(ctx, botID, api)
				if err != nil {
					return nil, err
				}
				request.Ref = Ref{BotID: botID, ID: int64(id)}
				ticket := &acpTicket{
					owner: a, request: request,
					routing: ModelRef{Provider: agent.Model.Provider, ModelID: agent.Model.ModelId},
				}
				return &harness.GenerationRequest{Messages: []ai.Message{ticket}}, nil
			},
		}),
	}}
}

func (a *Bots) acpInput(ctx context.Context, botID string, api harness.HookApi) (AcpRequest, error) {
	id := api.ConversationId()
	live, err := durable.Snapshot(ctx, api, harness.LiveDoc, id)
	if err != nil || live == nil || live.Run == nil || live.Run.TaskId != api.TaskId() {
		return AcpRequest{}, err
	}
	a.mu.Lock()
	resource := a.resources[botID]
	a.mu.Unlock()
	if resource == nil {
		return AcpRequest{}, ErrClosed
	}
	inputs := live.Run.Inputs
	if len(inputs) == 2 {
		// Main Stop admits a Continue after placing the one queued input.
		resume, err := resource.store.Submission(ctx, inputs[1])
		if err != nil || resume == nil || resume.Type != durable.SubmissionTypeContinue ||
			resume.RequestId == nil || !strings.HasPrefix(*resume.RequestId, stopResumePrefix) {
			return AcpRequest{}, err
		}
		inputs = inputs[:1]
	}
	if len(inputs) != 1 {
		return AcpRequest{}, nil
	}
	// Run.First can be a context write that precedes the placed input.
	sub, err := resource.store.Submission(ctx, inputs[0])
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
			return AcpRequest{RequestID: m.RequestID, InputID: int64(entry.Id), TaskID: int64(api.TaskId()), Target: m.ACP, EntryKind: entry.Kind, Text: userText(input.Content), Attachments: m.Attachments}, nil
		}
	}
	return AcpRequest{}, nil
}

type acpTicket struct {
	ai.UserMessage
	owner   *Bots
	request AcpRequest
	routing ModelRef
	used    atomic.Bool
}

func isAcpModel(model *ai.Model) bool {
	return model != nil && IsCLIAPI(string(model.ProviderMeta.API))
}

func rejectAcpRequest(model *ai.Model) *ai.AssistantMessageEventStream {
	response := newAcpResponse(model)
	response.finish("No eligible ACP input was found.")
	return response.stream
}

// acpNextWait limits the time without a response after the CLI inserts a steered input.
const acpNextWait = 10 * time.Second

// acpRun lets one CLI turn continue in the response of a steered input.
type acpRun struct {
	ctx      context.Context
	cancel   context.CancelFunc
	detach   func() bool
	response *acpResponse
	taskID   durable.TaskId
	next     chan acpSegment
}

type acpSegment struct {
	ctx      context.Context
	request  AcpRequest
	response *acpResponse
}

func (r *acpRun) attach(s acpSegment) {
	r.response, r.taskID = s.response, durable.TaskId(s.request.TaskID)
	// PiG cancels the stream context on Stop and shutdown.
	r.detach = context.AfterFunc(s.ctx, r.cancel)
}

// join gives the response to the CLI turn that already holds its input.
func (r *acpRun) join(s acpSegment) bool {
	select {
	case r.next <- s:
		return true
	case <-r.ctx.Done():
		return false
	}
}

func (r *acpRun) advance() (AcpRequest, bool) {
	if !r.detach() {
		return AcpRequest{}, false // Stop came first.
	}
	prior := r.response
	// These cards get no more updates. An open call would show as an error.
	for id, index := range prior.tools {
		if index < 0 {
			continue
		}
		call := prior.msg.Content[index].(ai.ToolCall) //nolint:forcetypeassert // The tool index contains only ToolCall blocks.
		switch call.Arguments["status"] {
		case "completed", "failed", "cancelled":
		default:
			prior.tool(r.taskID, AcpToolUpdate{ID: id.id, plan: id.plan, Status: "completed"})
		}
	}
	prior.finish("")
	r.response = newAcpResponse(nil)
	select {
	case s := <-r.next:
		// Tool calls stay with the earlier response. A CLI plan can keep changing.
		for id := range prior.tools {
			if !id.plan {
				s.response.tools[id] = -1
			}
		}
		r.attach(s)
		return s.request, true
	case <-r.ctx.Done():
		return AcpRequest{}, false
	case <-time.After(acpNextWait):
		r.cancel()
		return AcpRequest{}, false
	}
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
	// Catalog.Close joins this work so process cleanup and the final receipt can still use storage.
	a.Catalog.work.Go(func() {
		_ = response.stream.Push(ai.StartEvent{Partial: &response.msg})
		segment := acpSegment{ctx: ctx, request: ticket.request, response: response}
		if active, ok := a.acpRuns.Load(ticket.request.RequestID); ok && active.(*acpRun).join(segment) { //nolint:forcetypeassert // This map stores runs only.
			return
		}
		// The CLI turn can outlive the stream that started it.
		runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		defer cancel()
		run := &acpRun{ctx: runCtx, cancel: cancel, next: make(chan acpSegment)}
		run.attach(segment)
		answer, failure := a.config.AcpTurn(runCtx, ticket.request, AcpStream{
			OnText:     func(delta string) { run.response.chunk(delta, false) },
			OnThinking: func(delta string) { run.response.chunk(delta, true) },
			OnTool:     func(update AcpToolUpdate) { run.response.tool(run.taskID, update) },
			OnUsage:    func(usage ai.Usage) { run.response.msg.Usage = usage },
			Next: func(id string) (AcpRequest, bool) {
				a.acpRuns.Store(id, run)
				defer a.acpRuns.Delete(id)
				return run.advance()
			},
		})
		run.detach()
		response := run.response
		// An existing receipt can supply a confirmed answer without any deltas.
		if failure == "" && answer != "" && !response.hasText {
			response.chunk(answer, false)
		}
		response.finish(failure)
	})
	return response.stream
}

const acpToolNamespace = "dex.acp_tool"

// acpDexToolPrefix starts the name that Claude reports for a tool of the dex MCP server.
const acpDexToolPrefix = "mcp__dex__"

// isAcpDexMCPInputName reports whether a CLI tool name can carry a dex MCP call in its
// {ServerName, ToolName, Arguments} input. Regular CLI tools such as Bash are rejected so
// model-written inputs cannot impersonate a Dex tool.
func isAcpDexMCPInputName(name string) bool {
	return name == "" ||
		name == "call_mcp_tool" ||
		name == "default_api:call_mcp_tool" ||
		strings.HasPrefix(name, "[MCP Tool] ") ||
		strings.HasPrefix(name, "MCP Tool ")
}

// acpDexTool finds the Dex tool and its arguments in a CLI call to the dex MCP server. It is the
// one place that knows how each CLI reports such a call:
//   - Claude names the call mcp__dex__<tool> and sends the arguments as its input.
//   - Antigravity sends an empty or MCP-wrapper name and puts {ServerName, ToolName, Arguments} in its input.
//
// A call_tool call opens to the tool that it calls. The model writes the input, so only a call
// whose name matches isAcpDexMCPInputName can use the input form.
func acpDexTool(name string, input any) (tool string, args map[string]any, ok bool) {
	args, _ = input.(map[string]any)
	switch server, _ := args["ServerName"].(string); {
	case strings.HasPrefix(name, acpDexToolPrefix):
		tool = strings.TrimPrefix(name, acpDexToolPrefix)
	case isAcpDexMCPInputName(name) && server == "dex":
		tool, _ = args["ToolName"].(string)
		args, _ = args["Arguments"].(map[string]any)
	}
	if inner, _ := args["name"].(string); tool == "call_tool" && inner != "" {
		tool = inner
		args, _ = args["arguments"].(map[string]any)
	}
	return tool, args, tool != ""
}

type acpToolKey struct {
	id   string
	plan bool
}

type acpResponse struct {
	stream   *ai.AssistantMessageEventStream
	msg      ai.AssistantMessage
	open     int
	thinking bool
	text     strings.Builder
	hasText  bool
	tools    map[acpToolKey]int
}

func newAcpResponse(model *ai.Model) *acpResponse {
	r := &acpResponse{
		stream: ai.NewAssistantMessageEventStream(), open: -1, tools: map[acpToolKey]int{},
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
	prefix := "acp:"
	if update.plan {
		prefix = "acp:plan:"
	}
	id := prefix + strconv.FormatInt(int64(taskID), 10) + ":" + update.ID
	key := acpToolKey{id: update.ID, plan: update.plan}
	index, exists := r.tools[key]
	if index < 0 {
		return
	}
	if update.plan && !exists && update.Output == nil {
		// A removal can be the first update after a resume.
		update.Output = new("Plan removed.")
	}
	call := ai.ToolCall{ID: id, Namespace: acpToolNamespace}
	if exists {
		call = r.msg.Content[index].(ai.ToolCall) //nolint:forcetypeassert // The tool index contains only ToolCall blocks.
	} else {
		r.endBlock()
		index = len(r.msg.Content)
		r.tools[key] = index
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
	if loc := update.location; loc != nil {
		delete(args, "path")
		delete(args, "line")
		if loc.Path != "" {
			args["path"] = loc.Path
			if loc.Line > 0 {
				args["line"] = loc.Line
			}
		}
	}
	if update.Output != nil {
		args["output"] = *update.Output
	}
	call.Arguments = args
	title, _ := args["title"].(string)
	name, _ := args["name"].(string)
	kind, _ := args["kind"].(string)
	// The prefix keeps CLI labels out of the UI's Dex tool special cases.
	// The transcript shows calls to the dex MCP server under their Dex names.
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
