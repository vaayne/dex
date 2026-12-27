package ai

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type FauxModelDefinition struct {
	ID            string
	Reasoning     bool
	ContextWindow int
}
type FauxConfig struct {
	ProviderID      string
	Models          []FauxModelDefinition
	TokensPerSecond float64
}
type FauxProviderState struct{}
type FauxContentBlock = AssistantContentBlock
type FauxContentBlocks []FauxContentBlock
type FauxContentString string

type FauxToolCallOptions struct{ ID string }
type FauxAssistantMessageOptions struct {
	StopReason   string
	ErrorMessage string
}
type FauxResponse struct{ Content []FauxContentBlock }

func (r FauxResponse) AssistantMessage() AssistantMessage {
	return FauxAssistantMessage(FauxContentBlocks(r.Content), FauxAssistantMessageOptions{})
}
func FauxText(text string) TextContent { return TextContent{Text: text} }

var fauxCalls atomic.Uint64

func FauxToolCall(name string, args JSONObject, options *FauxToolCallOptions) ToolCall {
	var id string
	if options != nil {
		id = options.ID
	}
	if id == "" {
		id = fmt.Sprintf("call-%d", fauxCalls.Add(1))
	}
	return ToolCall{ID: id, Name: name, Arguments: args}
}

func FauxAssistantMessage(content any, options FauxAssistantMessageOptions) AssistantMessage {
	message := AssistantMessage{StopReason: StopReason(options.StopReason), ErrorMessage: options.ErrorMessage}
	if message.StopReason == "" {
		message.StopReason = StopReasonStop
	}
	switch value := content.(type) {
	case FauxContentString:
		message.Content = []AssistantContentBlock{TextContent{Text: string(value)}}
	case FauxContentBlocks:
		message.Content = []AssistantContentBlock(value)
	case AssistantContentBlock:
		message.Content = []AssistantContentBlock{value}
	}
	return message
}

type FauxResponseFactory func(TranscriptContext, StreamOptions, *FauxProviderState, *Model) (AssistantMessage, error)
type FauxResponseStep = any

func FauxFactoryStep(f FauxResponseFactory) FauxResponseStep { return f }

type FauxProvider struct {
	mu       sync.Mutex
	steps    []FauxResponseStep
	provider *ModelsProvider
	config   FauxConfig
}

func NewFauxProvider(config FauxConfig) *FauxProvider {
	mock := &FauxProvider{config: config}
	var models []AnyModel
	for _, definition := range config.Models {
		window := definition.ContextWindow
		if window == 0 {
			window = 128000
		}
		models = append(models, &Model{ID: definition.ID, DisplayName: definition.ID, Input: []ModelInputModality{ModelInputText},
			ProviderMeta: ProviderMetadata{API: "faux", Reasoning: definition.Reasoning}, Capabilities: ModelCapabilities{
				ContextWindow: window, MaxOutputTokens: 16384, SupportsToolUse: true,
			}})
	}
	mock.provider = CreateProvider(CreateProviderOptions{ID: config.ProviderID, Models: models, API: &ProviderStreams{
		Stream: mock.stream, StreamSimple: mock.stream,
	}})
	return mock
}
func (p *FauxProvider) Provider() *ModelsProvider { return p.provider }
func (p *FauxProvider) SetResponses(steps []FauxResponseStep) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.steps = slices.Clone(steps)
}
func (p *FauxProvider) AppendResponses(steps []FauxResponseStep) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.steps = append(p.steps, steps...)
}
func (p *FauxProvider) stream(ctx context.Context, model *Model, t TranscriptContext, o StreamOptions) (*AssistantMessageEventStream, error) {
	p.mu.Lock()
	var step FauxResponseStep
	if len(p.steps) > 0 {
		step = p.steps[0]
		p.steps[0] = nil
		p.steps = p.steps[1:]
	}
	p.mu.Unlock()
	out := NewAssistantMessageEventStream()
	go func() {
		message := responseMessage(model)
		if o.OnResponse != nil {
			if err := o.OnResponse(ctx, ProviderResponse{Status: 200}, model); err != nil {
				failResponse(ctx, out, message, err)
				return
			}
		}
		if err := ctx.Err(); err != nil {
			failResponse(ctx, out, message, err)
			return
		}
		var response AssistantMessage
		var err error
		switch step := step.(type) {
		case AssistantMessage:
			response = step
		case FauxResponseFactory:
			response, err = step(t, o, &FauxProviderState{}, model)
		default:
			err = fmt.Errorf("faux provider has no scripted response")
		}
		if err != nil {
			failResponse(ctx, out, message, err)
			return
		}
		content := response.Content
		response.Content = []AssistantContentBlock{}
		response.Provider, response.API, response.Model, response.Timestamp = message.Provider, message.API, message.Model, message.Timestamp
		estimate := EstimateContextTokens(t.Messages())
		if response.Usage.Input == 0 {
			hasAssistant := slices.ContainsFunc(t.Messages(), func(m Message) bool { return m.MessageRole() == "assistant" })
			tokens := estimate.UsageTokens + estimate.EstimatedTokens
			switch {
			case hasAssistant && tokens > 1:
				response.Usage.CacheRead = max(1, tokens/2)
				response.Usage.CacheWrite = max(1, tokens/4)
				response.Usage.Input = max(1, tokens-response.Usage.CacheRead-response.Usage.CacheWrite)
			case tokens > 1:
				response.Usage.CacheWrite = max(1, tokens/2)
				response.Usage.Input = tokens - response.Usage.CacheWrite
			default:
				response.Usage.Input = tokens
			}
		}
		if response.Usage.Output == 0 {
			response.Usage.Output = EstimateTextTokens(ContentText(content))
		}
		response.Usage.TotalTokens = response.Usage.Input + response.Usage.Output + response.Usage.CacheRead + response.Usage.CacheWrite
		if response.StopReason == StopReasonError {
			failResponse(ctx, out, &response, fmt.Errorf("%s", response.ErrorMessage))
			return
		}
		partial := response
		partial.StopReason = StopReasonPending
		_ = out.Push(StartEvent{Partial: &partial})
		for _, block := range content {
			if p.config.TokensPerSecond > 0 {
				delay := time.NewTimer(time.Duration(float64(time.Second) / p.config.TokensPerSecond))
				select {
				case <-ctx.Done():
					delay.Stop()
					failResponse(ctx, out, &response, ctx.Err())
					return
				case <-delay.C:
				}
			}
			response.Content = append(response.Content, block)
			partial = response
			partial.Content = slices.Clone(response.Content)
			partial.StopReason = StopReasonPending
			if text, ok := block.(TextContent); ok {
				_ = out.Push(TextDeltaEvent{ContentIndex: len(response.Content) - 1, Delta: text.Text, Partial: new(partial)})
			}
		}
		_ = out.Push(DoneEvent{Reason: response.StopReason, Message: &response})
	}()
	return out, nil
}
