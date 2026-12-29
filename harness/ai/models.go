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
	APIGoogleGenerativeAI    API = "google-generative-ai"
	APIAzureOpenAI           API = "azure-openai"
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
	ProviderID  string
	DirectoryID string
	Deployment  string
	APIVersion  string
	AuthHeader  string
	API         API
	BaseURL     string
	Headers     map[string]string
	Reasoning   bool
}
type ModelCapabilities struct {
	Google          GoogleCompat
	Completions     CompletionsCompat
	ContextWindow   int
	MaxOutputTokens int
	MaxThinking     ThinkingLevel
	SupportsImages  bool
	SupportsToolUse bool
}
type Model struct {
	route                         string
	ID                            string
	DisplayName                   string
	Input                         []ModelInputModality
	ProviderMeta                  ProviderMetadata
	Capabilities                  ModelCapabilities
	ThinkingLevelMap              ThinkingLevelMap
	SamplingParams                JSONObject
	SamplingParamsByThinkingLevel map[ModelThinkingLevel]JSONObject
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

type ProviderResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
}
type StreamOptions struct {
	complete          bool
	nativeGoogle      bool
	nativeCompletions bool
	nativeThinking    *GoogleThinking
	// MaxTokensSet distinguishes an explicit zero from the legacy default.
	MaxTokensSet    bool
	Temperature     *float64
	ThinkingBudgets map[ThinkingLevel]int
	ToolChoice      string
	// Completions accepts structured native tool choices and sampling overrides.
	ToolChoiceObject JSONObject
	SamplingParams   JSONObject
	// Google hooks run on the request body before encoding and on each decoded SSE event.
	OnPayload             func(context.Context, JSONObject, *Model) error
	OnProviderStreamEvent func(context.Context, JSONObject, *Model) error
	SessionID             string
	CacheRetention        string // Completions: "none", "short" (default), or "long".
	APIKey                string
	Headers               map[string]string
	Env                   map[string]string
	Fetch                 *http.Client
	Thinking              ThinkingLevel
	MaxTokens             int
	Region                string
	BearerToken           string
	OnResponse            func(context.Context, ProviderResponse, *Model) error
}
type ModelsStreamFunction func(context.Context, *Model, TranscriptContext, StreamOptions) (*AssistantMessageEventStream, error)

type ModelsProvider struct {
	routeBound        bool
	route             string
	ID, Name, BaseURL string
	Auth              func() *AuthResult
	StreamSimple      ModelsStreamFunction
	mu                sync.RWMutex
	models            []*Model
}

type CreateProviderOptions struct {
	BindRoute         bool
	Route             string
	ID, Name, BaseURL string
	Auth              func() *AuthResult
	API               ModelsStreamFunction
	Models            []*Model
}

func CreateProvider(o CreateProviderOptions) *ModelsProvider {
	p := &ModelsProvider{ID: o.ID, Name: cmp.Or(o.Name, o.ID), BaseURL: o.BaseURL, Auth: o.Auth, StreamSimple: o.API, routeBound: o.BindRoute, route: o.Route}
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
		model.route = p.route
		model.ProviderMeta.ProviderID = p.ID
		model.ProviderMeta.BaseURL = cmp.Or(model.ProviderMeta.BaseURL, p.BaseURL)
		prepared = append(prepared, &model)
	}
	p.mu.Lock()
	p.models = prepared
	p.mu.Unlock()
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
	if !m.closed {
		m.providers[p.ID] = p
	}
	m.mu.Unlock()
}

func (m *Models) DeleteProvider(id string) {
	m.mu.Lock()
	delete(m.providers, id)
	m.mu.Unlock()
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
	m.closed = true
	m.mu.Unlock()
}

func (m *Models) CompleteSimple(ctx context.Context, model *Model, request Context, options ...StreamOptions) *AssistantMessage {
	msg, err := m.stream(ctx, model, request, true, options).ResultContext(ctx)
	if err != nil {
		aborted := ResponseMessage(model)
		aborted.StopReason, aborted.ErrorMessage = StopReasonAborted, err.Error()
		return aborted
	}
	return msg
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
	if p.routeBound {
		p.mu.RLock()
		current := slices.ContainsFunc(p.models, func(candidate *Model) bool {
			a, b := candidate.ProviderMeta, model.ProviderMeta
			return candidate.ID == model.ID && candidate.route == model.route && a.DirectoryID == b.DirectoryID &&
				a.BaseURL == b.BaseURL && a.API == b.API && a.Deployment == b.Deployment && a.APIVersion == b.APIVersion && a.AuthHeader == b.AuthHeader
		})
		p.mu.RUnlock()
		if !current {
			return failedStream(ctx, model, fmt.Errorf("provider connection or model changed"))
		}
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
	if p.StreamSimple == nil {
		return failedStream(ctx, model, fmt.Errorf("unsupported API %q", model.ProviderMeta.API))
	}
	result, err := p.StreamSimple(ctx, model, NormalizeContext(request), o)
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
	_ = out.Push(StreamEvent{Type: EventError, Reason: m.StopReason, Message: m})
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
