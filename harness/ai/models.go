package ai

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

type API string

const (
	APIOpenAICompletions     API = "openai-completions"
	APIOpenAIResponses       API = "openai-responses"
	APIAnthropicMessages     API = "anthropic-messages"
	APIBedrockConverseStream API = "bedrock-converse-stream"
)

type ThinkingLevel string
type ModelThinkingLevel string

const (
	ThinkingOff     ModelThinkingLevel = "off"
	ThinkingMinimal ModelThinkingLevel = "minimal"
	ThinkingLow     ModelThinkingLevel = "low"
	ThinkingMedium  ModelThinkingLevel = "medium"
	ThinkingHigh    ModelThinkingLevel = "high"
	ThinkingXHigh   ModelThinkingLevel = "xhigh"
	ThinkingMax     ModelThinkingLevel = "max"

	ThinkingLevelMinimal = ThinkingLevel(ThinkingMinimal)
	ThinkingLevelLow     = ThinkingLevel(ThinkingLow)
	ThinkingLevelMedium  = ThinkingLevel(ThinkingMedium)
	ThinkingLevelHigh    = ThinkingLevel(ThinkingHigh)
	ThinkingLevelXHigh   = ThinkingLevel(ThinkingXHigh)
	ThinkingLevelMax     = ThinkingLevel(ThinkingMax)
)

func (l ModelThinkingLevel) ReasoningOption() ThinkingLevel {
	if l == ThinkingOff {
		return ""
	}
	return ThinkingLevel(l)
}

type ThinkingLevelMap map[ModelThinkingLevel]*string
type ModelInputModality = string

const (
	ModelInputText  ModelInputModality = "text"
	ModelInputImage ModelInputModality = "image"
)

type ProviderMetadata struct {
	ProviderID string
	API        API
	BaseURL    string
	Headers    map[string]string

	Reasoning bool
}
type ModelCapabilities struct {
	ContextWindow   int
	MaxOutputTokens int
	MaxThinking     ThinkingLevel
	SupportsImages  bool
	SupportsToolUse bool
}
type Model struct {
	ID               string
	DisplayName      string
	Input            []ModelInputModality
	ProviderMeta     ProviderMetadata
	Capabilities     ModelCapabilities
	ThinkingLevelMap ThinkingLevelMap
}

func (m *Model) ProviderID() string { return m.ProviderMeta.ProviderID }
func GetSupportedThinkingLevels(m *Model) []ModelThinkingLevel {
	if m == nil || !m.ProviderMeta.Reasoning {
		return []ModelThinkingLevel{ThinkingOff}
	}
	all := []ModelThinkingLevel{ThinkingOff, ThinkingMinimal, ThinkingLow, ThinkingMedium, ThinkingHigh, ThinkingXHigh, ThinkingMax}
	maxCap := slices.Index(all, ModelThinkingLevel(m.Capabilities.MaxThinking))
	if maxCap < 0 {
		maxCap = 4
	}
	out := make([]ModelThinkingLevel, 0, len(all))
	for i, level := range all {
		native, defined := m.ThinkingLevelMap[level]
		if (defined && native != nil) || (!defined && i <= maxCap) {
			out = append(out, level)
		}
	}
	return out
}
func ClampThinkingLevel(m *Model, level ModelThinkingLevel) ModelThinkingLevel {
	levels := GetSupportedThinkingLevels(m)
	all := []ModelThinkingLevel{ThinkingOff, ThinkingMinimal, ThinkingLow, ThinkingMedium, ThinkingHigh, ThinkingXHigh, ThinkingMax}
	wanted := slices.Index(all, level)
	for _, candidate := range slices.Backward(levels) {
		if slices.Index(all, candidate) <= wanted {
			return candidate
		}
	}
	if len(levels) > 0 {
		return levels[0]
	}
	return ThinkingOff
}

type ProviderHeaders = map[string]*string
type ProviderResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
}
type StreamOptions struct {
	complete    bool
	APIKey      string
	Signal      context.Context
	Headers     ProviderHeaders
	Env         map[string]string
	Fetch       *http.Client
	Thinking    ThinkingLevel
	MaxTokens   int
	Region      string
	BearerToken string
	OnResponse  func(context.Context, ProviderResponse, *Model) error
}
type ModelsStreamFunction func(context.Context, *Model, TranscriptContext, StreamOptions) (*AssistantMessageEventStream, error)
type ModelsProvider struct {
	ID, Name, BaseURL string
	Auth              func() *AuthResult
	StreamSimple      ModelsStreamFunction
	mu                sync.RWMutex
	models            []*Model
}

type CreateProviderOptions struct {
	ID, Name, BaseURL string
	Auth              func() *AuthResult
	API               ModelsStreamFunction
	Models            []*Model
}

func CreateProvider(o CreateProviderOptions) *ModelsProvider {
	p := &ModelsProvider{ID: o.ID, Name: cmp.Or(o.Name, o.ID), BaseURL: o.BaseURL, Auth: o.Auth, StreamSimple: o.API}
	p.SetModels(o.Models)
	return p
}

func (p *ModelsProvider) SetModels(models []*Model) {
	prepared := make([]*Model, 0, len(models))
	for _, m := range models {
		if m == nil {
			continue
		}
		model := *m
		model.ProviderMeta.ProviderID = p.ID
		model.ProviderMeta.BaseURL = cmp.Or(model.ProviderMeta.BaseURL, p.BaseURL)
		prepared = append(prepared, &model)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.models = prepared
}

func (p *ModelsProvider) GetModels() []*Model {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]*Model, len(p.models))
	for i, m := range p.models {
		out[i] = new(*m)
	}
	return out
}

type Models struct {
	mu        sync.RWMutex
	providers map[string]*ModelsProvider
	closed    bool
}

func CreateModels() *Models { return &Models{providers: make(map[string]*ModelsProvider)} }
func (m *Models) SetProvider(p *ModelsProvider) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closed {
		m.providers[p.ID] = p
	}
}
func (m *Models) DeleteProvider(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.providers, id)
}
func (m *Models) GetProvider(id string) *ModelsProvider {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.providers[id]
}
func (m *Models) GetProviders() []*ModelsProvider {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := slices.Collect(maps.Values(m.providers))
	slices.SortFunc(out, func(a, b *ModelsProvider) int { return strings.Compare(a.ID, b.ID) })
	return out
}
func (m *Models) GetModel(provider, id string) *Model {
	p := m.GetProvider(provider)
	if p == nil {
		return nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, model := range p.models {
		if model.ID == id {
			return new(*model)
		}
	}
	return nil
}
func (m *Models) GetAvailable(ctx context.Context) ([]*Model, error) {
	var models []*Model
	for _, p := range m.GetProviders() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if p.Auth == nil || p.Auth() != nil {
			models = append(models, p.GetModels()...)
		}
	}
	return models, nil
}
func (m *Models) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
}
func resultWithContext(ctx context.Context, model *Model, stream *AssistantMessageEventStream) *AssistantMessage {
	msg, err := stream.ResultContext(ctx)
	if err != nil {
		m := ResponseMessage(model)
		m.StopReason = StopReasonAborted
		m.ErrorMessage = err.Error()
		return m
	}
	return msg
}
func (m *Models) CompleteSimple(ctx context.Context, model *Model, request Context, options ...StreamOptions) *AssistantMessage {
	return resultWithContext(ctx, model, m.stream(ctx, model, request, true, options))
}
func (m *Models) StreamSimple(ctx context.Context, model *Model, request Context, options ...StreamOptions) *AssistantMessageEventStream {
	return m.stream(ctx, model, request, false, options)
}
func (m *Models) stream(ctx context.Context, model *Model, request Context, complete bool, options []StreamOptions) *AssistantMessageEventStream {
	var o StreamOptions
	if len(options) > 0 {
		o = options[0]
	}
	o.complete = complete
	o.Signal = ctx
	if err := ctx.Err(); err != nil {
		return failedStream(ctx, model, err)
	}
	if model == nil {
		return failedStream(ctx, model, fmt.Errorf("model is required"))
	}
	p := m.GetProvider(model.ProviderID())
	if p == nil {
		return failedStream(ctx, model, fmt.Errorf("provider %q is not registered", model.ProviderID()))
	}
	if o.APIKey == "" && p.Auth != nil {
		auth := p.Auth()
		if auth == nil {
			return failedStream(ctx, model, fmt.Errorf("missing credentials for %s", p.ID))
		}
		o.APIKey = auth.APIKey
		if len(auth.Env) > 0 {
			env := maps.Clone(auth.Env)
			maps.Copy(env, o.Env)
			o.Env = env
		}
	}
	stream := p.StreamSimple
	if stream == nil {
		return failedStream(ctx, model, fmt.Errorf("unsupported API %q", model.ProviderMeta.API))
	}
	result, err := stream(ctx, model, NormalizeContext(request), o)
	if err != nil {
		return failedStream(ctx, model, err)
	}
	return result
}
func ResponseMessage(model *Model) *AssistantMessage {
	m := &AssistantMessage{Content: []AssistantContentBlock{}, StopReason: StopReasonPending, Timestamp: time.Now().UnixMilli()}
	if model != nil {
		m.Model, m.API, m.Provider = model.ID, model.ProviderMeta.API, model.ProviderID()
	}
	return m
}
func failedStream(ctx context.Context, model *Model, err error) *AssistantMessageEventStream {
	out := NewAssistantMessageEventStream()
	FailResponse(ctx, out, ResponseMessage(model), err)
	return out
}
func FailResponse(ctx context.Context, out *AssistantMessageEventStream, m *AssistantMessage, err error) {
	m.StopReason, m.ErrorMessage = StopReasonError, err.Error()
	if ctx.Err() != nil {
		m.StopReason, m.ErrorMessage = StopReasonAborted, "Request was aborted"
	}
	_ = out.Push(ErrorEvent{Reason: m.StopReason, Error: m})
}

func (m *Models) FetchDeferred(ctx context.Context, model *Model, handle DeferredHandle, _ ...DeferredFetchOptions) *AssistantMessage {
	return resultWithContext(ctx, model, failedStream(ctx, model, fmt.Errorf("provider %q has no deferred fetch for %q", handle.Provider, handle.ID)))
}
func (m *Models) CancelDeferred(ctx context.Context, _ *Model, handle DeferredHandle, _ ...DeferredCancelOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return fmt.Errorf("provider %q has no deferred cancellation for %q", handle.Provider, handle.ID)
}

func IsContextOverflow(message AssistantMessage, contextWindow int) bool {
	if contextWindow > 0 && message.Usage.Input > contextWindow {
		return true
	}
	text := strings.ToLower(message.ErrorMessage)
	for _, phrase := range []string{"context_length_exceeded", "maximum context length", "context window exceeded", "prompt is too long", "input is too long", "too many tokens for the current model", "request too large for model"} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}
