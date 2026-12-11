package engine

import (
	"context"
	"slices"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
)

func (a *Bots) modelsFor(botID string) durable.Models {
	return &botModels{
		Models:  a.Catalog.Models,
		catalog: a.Catalog,
		acp: func(ctx context.Context, model *ai.Model, ticket *acpTicket) *ai.AssistantMessageEventStream {
			return a.streamAcp(ctx, botID, model, ticket)
		},
		contextWindow: func(ctx context.Context) int {
			if a.config.ContextWindow == nil {
				return 0
			}
			return a.config.ContextWindow(ctx, botID)
		},
		fallback: func(ctx context.Context) ModelRef {
			if a.config.FallbackModel == nil {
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
	catalog       *Catalog
	acp           func(context.Context, *ai.Model, *acpTicket) *ai.AssistantMessageEventStream
	fallback      func(context.Context) ModelRef
	contextWindow func(context.Context) int
}

func (m *botModels) GetModel(provider, id string) *ai.Model {
	if resolved := m.Models.GetModel(provider, id); resolved != nil || m.catalog.IsACP(provider) {
		return m.limitContextWindow(context.Background(), resolved)
	}
	fb := m.fallback(context.Background())
	if fb.ModelID == "" || (fb.Provider == provider && fb.ModelID == id) {
		return nil
	}
	return m.limitContextWindow(context.Background(), m.Models.GetModel(fb.Provider, fb.ModelID))
}

func (m *botModels) limitContextWindow(ctx context.Context, model *ai.Model) *ai.Model {
	if model == nil || isAcpModel(model) || model.Capabilities.ContextWindow <= 0 {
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
	return m.StreamSimple(ctx, model, request, options...).Result()
}

func (m *botModels) StreamSimple(ctx context.Context, model *ai.Model, request ai.Context, options ...ai.StreamOptions) *ai.AssistantMessageEventStream {
	if len(request.Messages) == 1 {
		if ticket, ok := request.Messages[0].(*acpTicket); ok {
			// Even a model replaced mid-request must not see an ACP ticket.
			return m.acp(ctx, model, ticket)
		}
	}
	if isAcpModel(model) {
		return rejectAcpRequest(model)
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

	m.catalog.mu.Lock()
	if m.catalog.closed {
		m.catalog.mu.Unlock()
		return m.Models.StreamSimple(ctx, model, request, options...)
	}
	out := ai.NewAssistantMessageEventStream()
	m.catalog.work.Go(func() {
		m.streamWithFallback(ctx, out, model, fbModel, request, options)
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
			if msg.API == "acp" {
				for _, block := range msg.Content {
					if call, ok := block.(ai.ToolCall); ok && call.Namespace == acpToolNamespace {
						if cliCalls == nil {
							cliCalls = make(map[string]bool)
						}
						cliCalls[call.ID] = true
					}
				}
				msg.Content = acpTextBlocks(msg.Content)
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

func acpTextBlocks(content []ai.AssistantContentBlock) []ai.AssistantContentBlock {
	var text []ai.AssistantContentBlock
	for _, block := range content {
		switch block := block.(type) {
		case ai.TextContent:
			if block.Text != "" {
				text = append(text, ai.TextContent{Text: block.Text})
			}
		case ai.ToolCall:
			if block.Namespace == acpToolNamespace {
				text = append(text, ai.TextContent{Text: acpToolLine(block)})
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
) {
	primary := m.Models.StreamSimple(ctx, primaryModel, request, options...)
	// An empty start is held back so a failover can replace the whole response.
	var pendingStart *ai.StartEvent
	flush := func() {
		if pendingStart != nil {
			_ = out.Push(*pendingStart)
			pendingStart = nil
		}
	}
	emitted := false
	failover := false
	for event := range primary.Events(ctx) {
		switch e := event.(type) {
		case ai.StartEvent:
			if !emitted && (e.Partial == nil || len(e.Partial.Content) == 0) {
				pendingStart = &e
				continue
			}
		case ai.ErrorEvent:
			if shouldFailover(ctx, emitted, e) {
				// Leave the primary iteration before reading the fallback. PiG runs each stream
				// iteration as a turn of one shared continuation executor, so a fallback read
				// nested in this loop would wait for the turn that this loop holds.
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
		if _, done := event.(ai.DoneEvent); done {
			out.End()
			return
		}
	}
	if failover {
		// The original request was already prepared for the primary model.
		fallbackModel = m.limitContextWindow(ctx, fallbackModel)
		forward(ctx, out, m.Models.StreamSimple(ctx, fallbackModel, request, fallbackStreamOptions(fallbackModel, options)...), fallbackModel)
		return
	}
	flush()
	finish(ctx, out, primary, primaryModel)
}

// forward copies src into out until a terminal event.
func forward(ctx context.Context, out, src *ai.AssistantMessageEventStream, model *ai.Model) {
	for event := range src.Events(ctx) {
		_ = out.Push(event)
		switch event.(type) {
		case ai.DoneEvent, ai.ErrorEvent:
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
	_ = out.Push(ai.ErrorEvent{Reason: ai.StopReasonAborted, Error: msg})
	out.End(msg)
}

func shouldFailover(ctx context.Context, emitted bool, errEv ai.ErrorEvent) bool {
	if emitted || ctx.Err() != nil || errEv.Reason != ai.StopReasonError {
		return false
	}
	return errEv.Error == nil || !ai.IsContextOverflow(*errEv.Error, 0)
}

func fallbackStreamOptions(fbModel *ai.Model, options []ai.StreamOptions) []ai.StreamOptions {
	fbOpts := slices.Clone(options)
	if len(fbOpts) > 0 {
		fbOpts[0].APIKey = ""
		if !fbModel.ProviderMeta.Reasoning {
			fbOpts[0].Thinking = ""
		}
	}
	return fbOpts
}
