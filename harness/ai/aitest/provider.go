// Package aitest provides scripted models for tests and the faux server.
package aitest

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vaayne/dex/harness/ai"
)

type ModelDefinition struct {
	ID            string
	Reasoning     bool
	ContextWindow int
}
type Config struct {
	ProviderID      string
	Models          []ModelDefinition
	TokensPerSecond float64
	Reply           ResponseFactory
}
type ToolCallOptions struct{ ID string }
type AssistantMessageOptions struct {
	StopReason   string
	ErrorMessage string
}

var fauxCalls atomic.Uint64

func ToolCall(name string, args ai.JSONObject, options *ToolCallOptions) ai.ToolCall {
	var id string
	if options != nil {
		id = options.ID
	}
	if id == "" {
		id = fmt.Sprintf("call-%d", fauxCalls.Add(1))
	}
	return ai.ToolCall{ID: id, Name: name, Arguments: args}
}

func AssistantMessage(content any, options AssistantMessageOptions) ai.AssistantMessage {
	message := ai.AssistantMessage{StopReason: ai.StopReason(options.StopReason), ErrorMessage: options.ErrorMessage}
	if message.StopReason == "" {
		message.StopReason = ai.StopReasonStop
	}
	switch value := content.(type) {
	case string:
		message.Content = []ai.AssistantContentBlock{ai.TextContent{Text: value}}
	case []ai.AssistantContentBlock:
		message.Content = value
	case ai.AssistantContentBlock:
		message.Content = []ai.AssistantContentBlock{value}
	}
	return message
}

type ResponseFactory func(context.Context, ai.TranscriptContext, ai.StreamOptions, *ai.Model) (ai.AssistantMessage, error)
type ResponseStep = any

type Provider struct {
	mu       sync.Mutex
	steps    []ResponseStep
	provider *ai.ModelsProvider
	config   Config
}

func NewProvider(config Config) *Provider {
	mock := &Provider{config: config}
	var models []*ai.Model
	for _, definition := range config.Models {
		window := definition.ContextWindow
		if window == 0 {
			window = 128000
		}
		models = append(models, &ai.Model{ID: definition.ID, DisplayName: definition.ID, Input: []ai.ModelInputModality{ai.ModelInputText},
			ProviderMeta: ai.ProviderMetadata{API: "faux", Reasoning: definition.Reasoning}, Capabilities: ai.ModelCapabilities{
				ContextWindow: window, MaxOutputTokens: 16384, SupportsToolUse: true,
			}})
	}
	mock.provider = ai.CreateProvider(ai.CreateProviderOptions{ID: config.ProviderID, Models: models, API: mock.stream})
	return mock
}
func (p *Provider) Provider() *ai.ModelsProvider { return p.provider }
func (p *Provider) SetResponses(steps []ResponseStep) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.steps = slices.Clone(steps)
}
func (p *Provider) stream(ctx context.Context, model *ai.Model, t ai.TranscriptContext, o ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
	p.mu.Lock()
	var step ResponseStep
	if p.config.Reply != nil {
		step = p.config.Reply
	}
	if len(p.steps) > 0 {
		step = p.steps[0]
		p.steps[0] = nil
		p.steps = p.steps[1:]
	}
	p.mu.Unlock()
	out := ai.NewAssistantMessageEventStream()
	go func() {
		message := ai.ResponseMessage(model)
		if o.OnResponse != nil {
			if err := o.OnResponse(ctx, ai.ProviderResponse{Status: 200}, model); err != nil {
				ai.FailResponse(ctx, out, message, err)
				return
			}
		}
		if err := ctx.Err(); err != nil {
			ai.FailResponse(ctx, out, message, err)
			return
		}
		var response ai.AssistantMessage
		var err error
		switch step := step.(type) {
		case ai.AssistantMessage:
			response = step
		case ResponseFactory:
			response, err = step(ctx, t, o, model)
		default:
			err = fmt.Errorf("faux provider has no scripted response")
		}
		if err != nil {
			ai.FailResponse(ctx, out, message, err)
			return
		}
		content := response.Content
		response.Content = []ai.AssistantContentBlock{}
		response.Provider, response.API, response.Model, response.Timestamp = message.Provider, message.API, message.Model, message.Timestamp
		estimate := ai.EstimateContextTokens(t.Messages())
		if response.Usage.Input == 0 {
			hasAssistant := slices.ContainsFunc(t.Messages(), func(m ai.Message) bool { return m.MessageRole() == "assistant" })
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
			response.Usage.Output = ai.EstimateTextTokens(ai.ContentText(content))
		}
		response.Usage.TotalTokens = response.Usage.Input + response.Usage.Output + response.Usage.CacheRead + response.Usage.CacheWrite
		if response.StopReason == ai.StopReasonError {
			ai.FailResponse(ctx, out, &response, fmt.Errorf("%s", response.ErrorMessage))
			return
		}
		partial := response
		partial.StopReason = ai.StopReasonPending
		_ = out.Push(ai.StreamEvent{Type: ai.EventStart, Message: &partial})
		for _, block := range content {
			if p.config.TokensPerSecond > 0 {
				delay := time.NewTimer(time.Duration(float64(time.Second) / p.config.TokensPerSecond))
				select {
				case <-ctx.Done():
					delay.Stop()
					ai.FailResponse(ctx, out, &response, ctx.Err())
					return
				case <-delay.C:
				}
			}
			response.Content = append(response.Content, block)
			partial = response
			partial.Content = slices.Clone(response.Content)
			partial.StopReason = ai.StopReasonPending
			if text, ok := block.(ai.TextContent); ok {
				_ = out.Push(ai.StreamEvent{Type: ai.EventTextDelta, ContentIndex: len(partial.Content) - 1, Delta: text.Text, Message: &partial})
			}
		}
		_ = out.Push(ai.StreamEvent{Type: ai.EventDone, Reason: response.StopReason, Message: &response})
	}()
	return out, nil
}
