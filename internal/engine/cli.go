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

// PiG saves the extension name with each agent. Keep this durable identifier.
const cliExtensionName = "dex-local-acp"
const stopResumePrefix = "dex:stop:resume:"

// ErrCLIQueueFull means a follow-up already occupies the CLI queue slot.
var ErrCLIQueueFull = errors.New("the CLI follow-up slot is occupied")

// ErrCLITargetBusy means that changing the execution target must wait for native work to settle.
var ErrCLITargetBusy = errors.New("the session is still using another execution target")

// CLITarget is the configuration saved with a CLI input at native admission.
type CLITarget struct {
	CliRunnerID   string   `json:"cliRunnerId,omitempty"` // Older inputs use RunnerID for both locations.
	Model         ModelRef `json:"model"`
	RunnerID      string   `json:"runnerId"`
	Cwd           string   `json:"cwd"`
	ThinkingLevel string   `json:"thinkingLevel"`
	Instructions  string   `json:"instructions,omitempty"`
}

// CLIRequest identifies one placed input and its generation task.
type CLIRequest struct {
	Ref         Ref
	RequestID   string
	TaskID      int64
	InputID     int64
	Target      *CLITarget
	EntryKind   string
	Text        string
	Attachments []Attachment
}

func hasCLIExtension(agent *harness.AgentState) bool {
	if agent == nil {
		return false
	}
	selected := agent.Extensions
	return selected != nil && selected.Exact && len(selected.Names) == 1 && selected.Names[0] == cliExtensionName
}

func cliChange(model ModelRef) harness.AgentChange {
	return harness.AgentChange{
		Model:        harness.SetTo(durable.ModelRef{Provider: model.Provider, ModelId: model.ModelID}),
		Instructions: harness.Cleared[string](),
		Extensions:   harness.SetTo(harness.ExtensionChange{List: []*Extension{{Name: cliExtensionName}}}),
		Compaction:   harness.SetTo(durable.CompactionSettings{Enabled: new(false)}),
	}
}

func (a *Bots) cliExtension(botID string, store durable.Storage) *Extension {
	return &Extension{Name: cliExtensionName, Hooks: []durable.HookRegistration{
		harness.Hook(harness.GenerationTask, &harness.GenerationHooks{
			BeforeRequest: func(ctx context.Context, _ harness.GenerationRequest, api harness.HookApi) (*harness.GenerationRequest, error) {
				id := api.ConversationId()
				agent, err := durable.Snapshot(ctx, api, harness.AgentDoc, id)
				if err != nil {
					return nil, err
				}
				// A deleted or replaced provider must not send this session to an LLM.
				if agent == nil || agent.Model == nil {
					return nil, errors.New("the CLI provider is unavailable")
				}
				// PiG passes this request-only message to StreamSimple without serializing it.
				// Keep the ticket in the request, so a skipped stream leaves no state to clean up.
				request, err := cliInput(ctx, store, api)
				if err != nil {
					return nil, err
				}
				request.Ref = Ref{BotID: botID, ID: int64(id)}
				ticket := &cliTicket{
					owner: a, request: request,
					routing: ModelRef{Provider: agent.Model.Provider, ModelID: agent.Model.ModelId},
				}
				return &harness.GenerationRequest{Messages: []ai.Message{ticket}}, nil
			},
		}),
	}}
}

func cliInput(ctx context.Context, store durable.Storage, api harness.HookApi) (CLIRequest, error) {
	id := api.ConversationId()
	live, err := durable.Snapshot(ctx, api, harness.LiveDoc, id)
	if err != nil || live == nil || live.Run == nil || live.Run.TaskId != api.TaskId() {
		return CLIRequest{}, err
	}
	inputs := live.Run.Inputs
	if len(inputs) == 2 {
		// Main Stop admits a Continue after placing the one queued input.
		resume, err := store.Submission(ctx, inputs[1])
		if err != nil || resume == nil || resume.Type != durable.SubmissionTypeContinue ||
			resume.RequestId == nil || !strings.HasPrefix(*resume.RequestId, stopResumePrefix) {
			return CLIRequest{}, err
		}
		inputs = inputs[:1]
	}
	if len(inputs) != 1 {
		return CLIRequest{}, nil
	}
	// Run.First can be a context write that precedes the placed input.
	sub, err := store.Submission(ctx, inputs[0])
	if err != nil || sub == nil || sub.ConversationId != id || sub.Entry == nil || sub.RequestId == nil || *sub.RequestId == "" {
		return CLIRequest{}, err
	}
	entry, err := api.Entry(ctx, *sub.Entry)
	if err != nil || entry == nil || entry.ConversationId != id || !isDexInputEntry(entry.Kind) {
		return CLIRequest{}, err
	}
	m := metadata(entry.Data)
	if m.CLI == nil || m.RequestID != *sub.RequestId {
		return CLIRequest{}, nil
	}
	// Older inputs do not distinguish a direct CLI from OAR. Recover receipts only.
	if m.LegacyCLI {
		m.CLI = nil
	}
	for _, message := range entry.Model {
		if input, ok := message.(ai.UserMessage); ok {
			return CLIRequest{RequestID: m.RequestID, InputID: int64(entry.Id), TaskID: int64(api.TaskId()), Target: m.CLI, EntryKind: entry.Kind, Text: userText(input.Content), Attachments: m.Attachments}, nil
		}
	}
	return CLIRequest{}, nil
}

type cliTicket struct {
	ai.UserMessage
	owner   *Bots
	request CLIRequest
	routing ModelRef
	used    atomic.Bool
}

func isCLIModel(model *ai.Model) bool {
	return model != nil && IsCLIAPI(string(model.ProviderMeta.API))
}

func rejectCLIRequest(model *ai.Model) *ai.AssistantMessageEventStream {
	response := newCLIResponse(model)
	response.finish("No eligible CLI input was found.")
	return response.stream
}

func (a *Bots) streamCLI(ctx context.Context, botID string, model *ai.Model, ticket *cliTicket) *ai.AssistantMessageEventStream {
	if ticket == nil || ticket.owner != a || ticket.request.Ref.BotID != botID ||
		ticket.request.TaskID == 0 ||
		ticket.request.RequestID == "" || a.config.CLITurn == nil || !ticket.used.CompareAndSwap(false, true) {
		return rejectCLIRequest(model)
	}
	// While a provider is busy, the agent's model keeps routing its requests to CLI.
	// Each admitted input can select a different model of that same provider.
	if target := ticket.request.Target; target != nil {
		if target.Model.Provider != ticket.routing.Provider || target.Model.ModelID == "" {
			return rejectCLIRequest(model)
		}
	}
	// A nil target permits receipt recovery but cannot start a turn.
	if !isCLIModel(model) || !a.Catalog.IsCLI(ticket.routing.Provider) || model.ProviderID() != ticket.routing.Provider || model.ID != ticket.routing.ModelID {
		ticket.request.Target = nil
		model = cliBaseModel(ProviderSettings{ID: ticket.routing.Provider, API: "oar"}, ticket.routing.ModelID)
	}
	response := newCLIResponse(model)
	if target := ticket.request.Target; target != nil {
		response.msg.Model = target.Model.ModelID
	}
	a.Catalog.mu.Lock()
	defer a.Catalog.mu.Unlock()
	if a.Catalog.closed || ctx.Err() != nil {
		response.finish("The CLI request ended before Dex sent a prompt.")
		return response.stream
	}
	// Catalog.Close joins this work so process cleanup and the final receipt can still use storage.
	a.Catalog.work.Go(func() {
		_ = response.stream.Push(ai.StartEvent{Partial: &response.msg})
		answer, failure := a.config.CLITurn(ctx, ticket.request, CLIStream{
			OnText:     func(delta string) { response.chunk(delta, false) },
			OnThinking: func(delta string) { response.chunk(delta, true) },
			OnTool:     func(update CLIToolUpdate) { response.tool(durable.TaskId(ticket.request.TaskID), update) },
			OnUsage:    func(usage ai.Usage) { response.msg.Usage = usage },
		})
		if failure == "" {
			response.confirmAnswer(answer)
		}
		response.finish(failure)
	})
	return response.stream
}

const cliToolNamespace = "dex.cli_tool"

// Earlier Dex releases stored both OAR and direct CLI turns with these tags.
func cliMessage(api ai.API) bool { return api == "oar" || api == "acp" }
func cliToolNamespaceMatches(namespace string) bool {
	return namespace == cliToolNamespace || namespace == "dex.acp_tool"
}

// cliDexToolPrefix starts the name that Claude reports for a tool of the dex MCP server.
const cliDexToolPrefix = "mcp__dex__"

// isCLIDexMCPInputName reports whether a CLI tool name can carry a dex MCP call in its
// {ServerName, ToolName, Arguments} input. Regular CLI tools such as Bash are rejected so
// model-written inputs cannot impersonate a Dex tool.
func isCLIDexMCPInputName(name string) bool {
	return name == "" ||
		name == "call_mcp_tool" ||
		name == "default_api:call_mcp_tool" ||
		strings.HasPrefix(name, "[MCP Tool] ") ||
		strings.HasPrefix(name, "MCP Tool ")
}

// cliDexTool finds the Dex tool and its arguments in a CLI call to the dex MCP server. It is the
// one place that knows how each CLI reports such a call:
//   - Claude names the call mcp__dex__<tool> and sends the arguments as its input.
//   - Antigravity sends an empty or MCP-wrapper name and puts {ServerName, ToolName, Arguments} in its input.
//
// A call_tool call opens to the tool that it calls. The model writes the input, so only a call
// whose name matches isCLIDexMCPInputName can use the input form.
func cliDexTool(name string, input any) (tool string, args map[string]any, ok bool) {
	args, _ = input.(map[string]any)
	switch server, _ := args["ServerName"].(string); {
	case strings.HasPrefix(name, cliDexToolPrefix):
		tool = strings.TrimPrefix(name, cliDexToolPrefix)
	case isCLIDexMCPInputName(name) && server == "dex":
		tool, _ = args["ToolName"].(string)
		args, _ = args["Arguments"].(map[string]any)
	}
	if inner, _ := args["name"].(string); tool == "call_tool" && inner != "" {
		tool = inner
		args, _ = args["arguments"].(map[string]any)
	}
	return tool, args, tool != ""
}

type cliResponse struct {
	stream   *ai.AssistantMessageEventStream
	msg      ai.AssistantMessage
	open     int
	thinking bool
	text     strings.Builder
	hasText  bool
	tools    map[string]int
}

func newCLIResponse(model *ai.Model) *cliResponse {
	r := &cliResponse{
		stream: ai.NewAssistantMessageEventStream(), open: -1, tools: map[string]int{},
		msg: ai.AssistantMessage{API: "oar", StopReason: ai.StopReasonPending,
			Timestamp: time.Now().UnixMilli(), Content: []ai.AssistantContentBlock{}},
	}
	if model != nil {
		r.msg.Provider, r.msg.Model = model.ProviderID(), model.ID
	}
	return r
}

func (r *cliResponse) chunk(delta string, thinking bool) {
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

func (r *cliResponse) endBlock() {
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

func (r *cliResponse) tool(taskID durable.TaskId, update CLIToolUpdate) {
	prefix := "cli:"

	id := prefix + strconv.FormatInt(int64(taskID), 10) + ":" + update.ID
	key := update.ID
	index, exists := r.tools[key]
	call := ai.ToolCall{ID: id, Namespace: cliToolNamespace}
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
	name, _ := args["name"].(string)
	// The prefix keeps CLI labels out of the UI's Dex tool special cases.
	// The transcript shows calls to the dex MCP server under their Dex names.
	call.Name = "CLI: " + cmp.Or(name, "tool")
	r.msg.Content[index] = call
	// CLI sends whole tool fields, not JSON argument deltas. PiG assigns the
	// complete block from ToolCallEndEvent, including on subsequent updates.
	_ = r.stream.Push(ai.ToolCallEndEvent{ContentIndex: index, ToolCall: call, Partial: &r.msg})
}

// A resumed CLI can stream several partial replies. Only its last successful
// reply is final. Keep tool records and preserve block order on ordinary turns.
func (r *cliResponse) confirmAnswer(answer string) {
	if !r.hasText {
		r.chunk(answer, false)
		return
	}
	var text strings.Builder
	for _, block := range r.msg.Content {
		if part, ok := block.(ai.TextContent); ok {
			text.WriteString(part.Text)
		}
	}
	if text.String() == answer {
		return
	}
	r.endBlock()
	r.msg.Content = slices.DeleteFunc(r.msg.Content, func(block ai.AssistantContentBlock) bool {
		_, ok := block.(ai.TextContent)
		return ok
	})
	if answer != "" {
		r.msg.Content = append(r.msg.Content, ai.TextContent{Text: answer})
	}
}

func (r *cliResponse) finish(failure string) {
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
