package engine

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

func (a *Bots) modelsFor(botID string, store durable.Storage) durable.Models {
	return &botModels{
		Models:       a.Catalog.Models,
		runtimeID:    botID,
		chatClient:   a.config.ChatClient,
		chatFallback: a.config.ChatFallback,
		store:        store,
		catalog:      a.Catalog,
		cli: func(ctx context.Context, model *ai.Model, ticket *cliTicket) *ai.AssistantMessageEventStream {
			return a.streamCLI(ctx, botID, model, ticket)
		},
		contextWindow: func(ctx context.Context) int {
			if a.config.ContextWindow == nil {
				return 0
			}
			return a.config.ContextWindow(ctx, botID)
		},
		fallback: func(ctx context.Context) ModelRef {
			if a.config.ChatClient != nil || a.config.FallbackModel == nil {
				return ModelRef{}
			}
			return a.config.FallbackModel(ctx, botID)
		},
	}
}

// botModels wraps *ai.Models so a missing or failing primary model falls back to the bot's
// configured fallback model before any response content has streamed. Embedding *ai.Models
// preserves optional PiG interfaces (ModelsLister, ModelsCatalog).
type botModels struct {
	*ai.Models
	runtimeID     string
	chatClient    func(context.Context, string, ModelRef, string) *http.Client
	chatFallback  func(string) ModelRef
	store         durable.Storage
	catalog       *Catalog
	cli           func(context.Context, *ai.Model, *cliTicket) *ai.AssistantMessageEventStream
	fallback      func(context.Context) ModelRef
	contextWindow func(context.Context) int
}

func (m *botModels) GetModel(provider, id string) *ai.Model {
	if resolved := m.Models.GetModel(provider, id); resolved != nil {
		return m.limitContextWindow(context.Background(), resolved)
	}
	if m.catalog.needsModelIDs(provider) {
		return nil
	}
	fb := m.fallback(context.Background())
	if !m.catalog.IsCLI(provider) && fb.ModelID != "" && (fb.Provider != provider || fb.ModelID != id) {
		if fallback := m.Models.GetModel(fb.Provider, fb.ModelID); fallback != nil {
			return m.limitContextWindow(context.Background(), fallback)
		}
	}
	if !m.placedCLI(provider) {
		return nil
	}
	// PiG resolves the model before running the persisted CLI extension.
	// This placeholder permits receipt recovery and cannot dispatch a request.
	return &ai.Model{ID: id, ProviderMeta: ai.ProviderMetadata{ProviderID: provider, API: "dex-unavailable"}}
}

// Inspect only placed inputs on a failed lookup. Missing API models retain
// PiG's normal no_model outcome.
func (m *botModels) placedCLI(provider string) bool {
	ctx := context.Background()
	var cursor durable.Cursor
	for {
		page, err := m.store.ScanSubmissions(ctx, durable.SubmissionQuery{Status: new(durable.SubmissionPlaced)}, 64, cursor)
		if err != nil {
			return false
		}
		for _, input := range page.Items {
			if input.Entry == nil {
				continue
			}
			at, err := m.store.Entry(ctx, *input.Entry)
			if err == nil && at != nil {
				if target := metadata(at.Entry.Data).CLI; target != nil && target.Model.Provider == provider {
					return true
				}
			}
		}
		if page.Next == nil {
			return false
		}
		cursor = *page.Next
	}
}

func (m *botModels) limitContextWindow(ctx context.Context, model *ai.Model) *ai.Model {
	if model == nil || isCLIModel(model) || model.Capabilities.ContextWindow <= 0 {
		return model
	}
	window := m.contextWindow(ctx)
	if window <= 0 || window >= model.Capabilities.ContextWindow {
		return model
	}
	limited := *model
	limited.Capabilities.ContextWindow = window
	return &limited
}

func (m *botModels) CompleteSimple(ctx context.Context, model *ai.Model, request ai.Context, options ...ai.StreamOptions) *ai.AssistantMessage {
	msg, err := m.StreamSimple(ctx, model, request, options...).ResultContext(ctx)
	if err != nil {
		return &ai.AssistantMessage{StopReason: ai.StopReasonAborted, ErrorMessage: err.Error()}
	}
	return msg
}

func (m *botModels) StreamSimple(ctx context.Context, model *ai.Model, request ai.Context, options ...ai.StreamOptions) *ai.AssistantMessageEventStream {
	if len(request.Messages) == 1 {
		if ticket, ok := request.Messages[0].(*cliTicket); ok {
			// Route the private ticket before either HTTP model path can see it.
			return m.cli(ctx, model, ticket)
		}
	}
	if m.chatClient != nil && model != nil {
		return m.streamChat(ctx, model, request, options)
	}
	if model != nil && model.ProviderMeta.API == "dex-unavailable" {
		return rejectCLIRequest(model)
	}
	if isCLIModel(model) {
		return rejectCLIRequest(model)
	}
	request.Messages = apiHistory(request.Messages)
	fbRef := m.fallback(ctx)
	if model == nil || fbRef.ModelID == "" || (model.ProviderID() == fbRef.Provider && model.ID == fbRef.ModelID) {
		return m.Models.StreamSimple(ctx, model, request, options...)
	}
	fbModel := m.Models.GetModel(fbRef.Provider, fbRef.ModelID)
	if fbModel == nil {
		return m.Models.StreamSimple(ctx, model, request, options...)
	}

	return m.startFallback(ctx, model, fbModel, request, options, m.Models.StreamSimple)
}

func (m *botModels) streamChat(ctx context.Context, model *ai.Model, request ai.Context, options []ai.StreamOptions) *ai.AssistantMessageEventStream {
	if len(request.Messages) == 0 || isCLIModel(model) {
		return rejectChatRequest(model)
	}
	ticket, ok := request.Messages[0].(*chatTicket)
	if !ok {
		return rejectChatRequest(model)
	}
	request.Messages = apiHistory(request.Messages[1:])
	primary := ModelRef{Provider: model.ProviderID(), ModelID: model.ID}
	client := m.chatClient(ctx, m.runtimeID, primary, ticket.grant)
	if client == nil {
		return rejectChatRequest(model)
	}
	var opts ai.StreamOptions
	if len(options) > 0 {
		opts = options[0]
	}
	opts.Fetch = client
	if m.chatFallback == nil {
		return m.Models.StreamSimple(ctx, model, request, opts)
	}
	fallback := m.chatFallback(ticket.grant)
	if fallback.ModelID == "" || primary == fallback {
		return m.Models.StreamSimple(ctx, model, request, opts)
	}
	backup := m.Models.GetModel(fallback.Provider, fallback.ModelID)
	if backup == nil || isCLIModel(backup) {
		return m.Models.StreamSimple(ctx, model, request, opts)
	}
	return m.startFallback(ctx, model, backup, request, []ai.StreamOptions{opts},
		func(ctx context.Context, target *ai.Model, request ai.Context, options ...ai.StreamOptions) *ai.AssistantMessageEventStream {
			if target.ProviderID() == fallback.Provider && target.ID == fallback.ModelID {
				client := m.chatClient(ctx, m.runtimeID, fallback, ticket.grant)
				if client == nil {
					return rejectChatRequest(target)
				}
				options[0].Fetch = client
			}
			return m.Models.StreamSimple(ctx, target, request, options...)
		})
}

func (m *botModels) startFallback(ctx context.Context, model, fbModel *ai.Model, request ai.Context, options []ai.StreamOptions,
	stream func(context.Context, *ai.Model, ai.Context, ...ai.StreamOptions) *ai.AssistantMessageEventStream,
) *ai.AssistantMessageEventStream {
	m.catalog.mu.Lock()
	if m.catalog.closed {
		m.catalog.mu.Unlock()
		return stream(ctx, model, request, options...)
	}
	out := ai.NewAssistantMessageEventStream()
	m.catalog.work.Go(func() {
		m.streamWithFallback(ctx, out, model, fbModel, request, options, stream)
	})
	m.catalog.mu.Unlock()
	return out
}

// apiHistory converts CLI-owned tool records before a provider can interpret them
// as native tool calls. It leaves the recorded transcript unchanged.
func apiHistory(messages []ai.Message) []ai.Message {
	var result []ai.Message
	var cliCalls map[string]bool
	for i, message := range messages {
		changed := false
		switch msg := message.(type) {
		case ai.AssistantMessage:
			if cliMessage(msg.API) {
				for _, block := range msg.Content {
					if call, ok := block.(ai.ToolCall); ok && cliToolNamespaceMatches(call.Namespace) {
						if cliCalls == nil {
							cliCalls = make(map[string]bool)
						}
						cliCalls[call.ID] = true
					}
				}
				msg.Content = cliTextBlocks(msg.Content)
				message, changed = msg, true
				if len(msg.Content) == 0 {
					message = nil
				}
			}
		case ai.ToolResultMessage:
			if cliCalls[msg.ToolCallID] {
				message, changed = nil, true
			}
		}
		if changed && result == nil {
			result = append(make([]ai.Message, 0, len(messages)), messages[:i]...)
		}
		if result != nil && message != nil {
			result = append(result, message)
		}
	}
	if result == nil {
		return messages
	}
	return result
}

func cliTextBlocks(content []ai.AssistantContentBlock) []ai.AssistantContentBlock {
	var text []ai.AssistantContentBlock
	for _, block := range content {
		switch block := block.(type) {
		case ai.TextContent:
			if block.Text != "" {
				text = append(text, ai.TextContent{Text: block.Text})
			}
		case ai.ToolCall:
			if cliToolNamespaceMatches(block.Namespace) {
				text = append(text, ai.TextContent{Text: cliToolLine(block)})
			}
		}
	}
	return text
}

func (m *botModels) streamWithFallback(
	ctx context.Context,
	out *ai.AssistantMessageEventStream,
	primaryModel, fallbackModel *ai.Model,
	request ai.Context,
	options []ai.StreamOptions,
	stream func(context.Context, *ai.Model, ai.Context, ...ai.StreamOptions) *ai.AssistantMessageEventStream,
) {
	primary := stream(ctx, primaryModel, request, options...)
	// An empty start is held back so a failover can replace the whole response.
	var pendingStart *ai.StreamEvent
	flush := func() {
		if pendingStart != nil {
			_ = out.Push(*pendingStart)
			pendingStart = nil
		}
	}
	emitted := false
	failover := false
	for event := range primary.Events(ctx) {
		if event.Type == ai.EventStart {
			if !emitted && (event.Message == nil || len(event.Message.Content) == 0) {
				pendingStart = &event
				continue
			}
		} else if event.Type == ai.EventError {
			if shouldFailover(ctx, emitted, event) {
				// Leave the primary iteration before reading the fallback.
				failover = true
				break
			}
			flush()
			_ = out.Push(event)
			out.End()
			return
		}
		if failover {
			break
		}
		flush()
		emitted = true
		_ = out.Push(event)
		if event.Type == ai.EventDone {
			out.End()
			return
		}
	}
	if failover {
		// The original request was already prepared for the primary model.
		fallbackModel = m.limitContextWindow(ctx, fallbackModel)
		forward(ctx, out, stream(ctx, fallbackModel, request, fallbackStreamOptions(options)...), fallbackModel)
		return
	}
	flush()
	finish(ctx, out, primary, primaryModel)
}

// forward copies src into out until a terminal event.
func forward(ctx context.Context, out, src *ai.AssistantMessageEventStream, model *ai.Model) {
	for event := range src.Events(ctx) {
		_ = out.Push(event)
		if event.Type == ai.EventDone || event.Type == ai.EventError {
			out.End()
			return
		}
	}
	finish(ctx, out, src, model)
}

// finish ends out with the result of src, or as aborted when src ended without one.
func finish(ctx context.Context, out, src *ai.AssistantMessageEventStream, model *ai.Model) {
	if res, err := src.ResultContext(ctx); err == nil && res != nil {
		out.End(res)
		return
	}
	msg := &ai.AssistantMessage{
		API:          model.ProviderMeta.API,
		Provider:     model.ProviderID(),
		Model:        model.ID,
		Content:      []ai.AssistantContentBlock{},
		StopReason:   ai.StopReasonAborted,
		ErrorMessage: "Request was aborted",
		Timestamp:    time.Now().UnixMilli(),
	}
	_ = out.Push(ai.StreamEvent{Type: ai.EventError, Reason: ai.StopReasonAborted, Message: msg})
	out.End(msg)
}

func shouldFailover(ctx context.Context, emitted bool, errEv ai.StreamEvent) bool {
	if emitted || ctx.Err() != nil || errEv.Reason != ai.StopReasonError {
		return false
	}
	return errEv.Message == nil || !ai.IsContextOverflow(*errEv.Message, 0)
}

func fallbackStreamOptions(options []ai.StreamOptions) []ai.StreamOptions {
	fbOpts := slices.Clone(options)
	if len(fbOpts) > 0 {
		fbOpts[0].APIKey = ""
		fbOpts[0].Thinking = ""
	}
	return fbOpts
}
