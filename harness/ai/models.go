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
	Compat     *ModelCompat
	Reasoning  bool
}
type ModelCompat struct {
	SupportsStrictMode               *bool  `json:"supportsStrictMode,omitempty"`
	SupportsDeveloperRole            *bool  `json:"supportsDeveloperRole,omitempty"`
	SupportsReasoningEffort          *bool  `json:"supportsReasoningEffort,omitempty"`
	SupportsStore                    *bool  `json:"supportsStore,omitempty"`
	SupportsUsageInStreaming         *bool  `json:"supportsUsageInStreaming,omitempty"`
	MaxTokensField                   string `json:"maxTokensField,omitempty"`
	RequiresToolResultName           bool   `json:"requiresToolResultName,omitzero"`
	RequiresAssistantAfterToolResult bool   `json:"requiresAssistantAfterToolResult,omitzero"`
	RequiresThinkingAsText           bool   `json:"requiresThinkingAsText,omitzero"`
	ReasoningFormat                  string `json:"reasoningFormat,omitempty"`
}
type ModelCapabilities struct {
	ContextWindow       int
	MaxOutputTokens     int
	MaxThinking         ThinkingLevel
	SupportsImages      bool
	SupportsToolUse     bool
	InputCostPer1M      float64
	OutputCostPer1M     float64
	CacheReadCostPer1M  float64
	CacheWriteCostPer1M float64
}
type Model struct {
	ID                            string
	DisplayName                   string
	Input                         []ModelInputModality
	ProviderMeta                  ProviderMetadata
	Capabilities                  ModelCapabilities
	ThinkingLevelMap              ThinkingLevelMap
	SamplingParams                map[string]any
	SamplingParamsByThinkingLevel map[ModelThinkingLevel]map[string]any
	Rank                          float64
	Label                         string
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

type AnyModel = *Model
type ProviderHeaders = map[string]*string
type ProviderResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
}
type StreamOptions struct {
	complete              bool
	APIKey                string
	Signal                context.Context
	Headers               ProviderHeaders
	Env                   map[string]string
	Fetch                 *http.Client
	Thinking              ThinkingLevel
	MaxTokens             int
	Temperature           float64
	TemperatureSet        bool
	SamplingParams        map[string]any
	SessionID             string
	CacheRetention        string
	ToolChoice            any
	Region                string
	Profile               string
	BearerToken           string
	ReasoningEffort       string
	ReasoningSummary      string
	OnPayload             func(any, *Model) (any, error)
	OnResponse            func(context.Context, ProviderResponse, *Model) error
	OnProviderStreamEvent func(context.Context, any, *Model) error
}
type ModelsStreamFunction func(context.Context, *Model, TranscriptContext, StreamOptions) (*AssistantMessageEventStream, error)
type ProviderStreams struct{ Stream, StreamSimple ModelsStreamFunction }
type ModelsProvider struct {
	ID            string
	Name          string
	BaseURL       string
	Headers       ProviderHeaders
	Auth          ProviderAuth
	GetModels     func() ([]*Model, error)
	RefreshModels func(RefreshModelsContext) error
	Stream        ModelsStreamFunction
	StreamSimple  ModelsStreamFunction
}
type CreateProviderOptions struct {
	ID          string
	Name        *string
	BaseURL     string
	Headers     ProviderHeaders
	API         *ProviderStreams
	Auth        ProviderAuth
	Models      []AnyModel
	FetchModels func(RefreshModelsContext) ([]AnyModel, error)
}
type RefreshModelsContext struct {
	Signal       context.Context
	Stored       *ModelsStoreEntry
	Credential   *Credential
	AllowNetwork bool
}
type ModelsStoreEntry struct{ Models []AnyModel }

func CreateProvider(o CreateProviderOptions) *ModelsProvider {
	prepare := func(input []*Model) []*Model {
		models := make([]*Model, 0, len(input))
		for _, m := range input {
			if m == nil {
				continue
			}
			model := *m
			model.ProviderMeta.ProviderID = o.ID
			model.ProviderMeta.BaseURL = cmp.Or(model.ProviderMeta.BaseURL, o.BaseURL)
			models = append(models, &model)
		}
		return models
	}
	models := prepare(o.Models)
	var mu sync.RWMutex
	p := &ModelsProvider{ID: o.ID, Name: o.ID, BaseURL: o.BaseURL, Headers: o.Headers, Auth: o.Auth}
	if o.Name != nil {
		p.Name = *o.Name
	}
	p.GetModels = func() ([]*Model, error) {
		mu.RLock()
		defer mu.RUnlock()
		return prepare(models), nil
	}
	if o.API != nil {
		p.Stream, p.StreamSimple = o.API.Stream, o.API.StreamSimple
	}
	if o.FetchModels != nil {
		p.RefreshModels = func(refresh RefreshModelsContext) error {
			if !refresh.AllowNetwork {
				return nil
			}
			fetched, err := o.FetchModels(refresh)
			if err != nil {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			if err := refresh.Signal.Err(); err != nil {
				return err
			}
			models = prepare(fetched)
			return nil
		}
	}
	return p
}

type CreateModelsOptions struct {
	Credentials *InMemoryCredentialStore
	AuthContext *AuthContext
}
type Models struct {
	mu          sync.RWMutex
	providers   map[string]*ModelsProvider
	credentials *InMemoryCredentialStore
	auth        *AuthContext
	ctx         context.Context
	cancel      context.CancelFunc
	refreshes   sync.WaitGroup
	closed      bool
}

func CreateModels(options ...CreateModelsOptions) *Models {
	var o CreateModelsOptions
	if len(options) > 0 {
		o = options[0]
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Models{providers: make(map[string]*ModelsProvider), credentials: cmp.Or(o.Credentials, NewInMemoryCredentialStore()), auth: o.AuthContext, ctx: ctx, cancel: cancel}
}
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
	if p == nil || p.GetModels == nil {
		return nil
	}
	models, err := p.GetModels()
	if err != nil {
		return nil
	}
	for _, model := range models {
		if model.ID == id {
			return model
		}
	}
	return nil
}
func (m *Models) GetAvailable(ctx context.Context) ([]*Model, error) {
	var models []*Model
	for _, p := range m.GetProviders() {
		if p.Auth.APIKey != nil {
			auth, err := m.resolveAuth(ctx, p)
			if err != nil {
				return nil, err
			}
			if auth == nil {
				continue
			}
		}
		if p.GetModels != nil {
			list, err := p.GetModels()
			if err != nil {
				return nil, err
			}
			models = append(models, list...)
		}
	}
	return models, nil
}

type ModelsRefreshOptions struct {
	Providers    []string
	AllowNetwork *bool
}
type ModelsRefreshResult struct{ Errors map[string]error }

func (m *Models) Refresh(ctx context.Context, o ModelsRefreshOptions) ModelsRefreshResult {
	result := ModelsRefreshResult{Errors: make(map[string]error)}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return result
	}
	m.refreshes.Add(1)
	m.mu.Unlock()
	done := make(chan ModelsRefreshResult, 1)
	refreshCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-m.ctx.Done():
			cancel()
		case <-refreshCtx.Done():
		}
	}()
	go func() {
		defer m.refreshes.Done()
		result := ModelsRefreshResult{Errors: make(map[string]error)}
		for _, p := range m.GetProviders() {
			if p.RefreshModels == nil || (len(o.Providers) > 0 && !slices.Contains(o.Providers, p.ID)) {
				continue
			}
			credential, err := m.credentials.Get(refreshCtx, p.ID)
			if err == nil {
				err = p.RefreshModels(RefreshModelsContext{Signal: refreshCtx, Credential: credential, AllowNetwork: o.AllowNetwork == nil || *o.AllowNetwork})
			}
			if err != nil {
				result.Errors[p.ID] = err
			}
		}
		done <- result
	}()
	select {
	case result := <-done:
		return result
	case <-ctx.Done():
		return result
	case <-m.ctx.Done():
		return result
	}
}
func (m *Models) Close() {
	m.mu.Lock()
	m.closed = true
	m.cancel()
	m.mu.Unlock()
	m.refreshes.Wait()
}
func resultWithContext(ctx context.Context, model *Model, stream *AssistantMessageEventStream) *AssistantMessage {
	msg, err := stream.ResultContext(ctx)
	if err != nil {
		m := responseMessage(model)
		m.StopReason = StopReasonAborted
		m.ErrorMessage = err.Error()
		return m
	}
	return msg
}
func (m *Models) Complete(ctx context.Context, model *Model, request Context, options ...StreamOptions) *AssistantMessage {
	return resultWithContext(ctx, model, m.stream(ctx, model, request, false, true, options))
}
func (m *Models) CompleteSimple(ctx context.Context, model *Model, request Context, options ...StreamOptions) *AssistantMessage {
	return resultWithContext(ctx, model, m.stream(ctx, model, request, true, true, options))
}
func (m *Models) Stream(ctx context.Context, model *Model, request Context, options ...StreamOptions) *AssistantMessageEventStream {
	return m.stream(ctx, model, request, false, false, options)
}
func (m *Models) StreamSimple(ctx context.Context, model *Model, request Context, options ...StreamOptions) *AssistantMessageEventStream {
	return m.stream(ctx, model, request, true, false, options)
}
func (m *Models) stream(ctx context.Context, model *Model, request Context, simple, complete bool, options []StreamOptions) *AssistantMessageEventStream {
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
	if o.APIKey == "" {
		auth, err := m.resolveAuth(ctx, p)
		if err != nil {
			return failedStream(ctx, model, err)
		}
		if auth != nil {
			o.APIKey = auth.Auth.APIKey
			env := maps.Clone(auth.Env)
			if env == nil {
				env = make(map[string]string)
			}
			maps.Copy(env, o.Env)
			o.Env = env
			headers := maps.Clone(auth.Auth.Headers)
			if headers == nil {
				headers = make(ProviderHeaders)
			}
			maps.Copy(headers, o.Headers)
			o.Headers = headers
			if auth.Auth.BaseURL != "" {
				cloned := *model
				cloned.ProviderMeta.BaseURL = auth.Auth.BaseURL
				model = &cloned
			}
		} else if p.Auth.APIKey != nil {
			return failedStream(ctx, model, fmt.Errorf("missing credentials for %s", p.ID))
		}
	}
	stream := p.Stream
	if simple && p.StreamSimple != nil {
		stream = p.StreamSimple
	}
	if stream == nil {
		return failedStream(ctx, model, fmt.Errorf("unsupported API %q", model.ProviderMeta.API))
	}
	result, err := stream(ctx, model, NormalizeContext(request), o)
	if err != nil {
		return failedStream(ctx, model, err)
	}
	return result
}
func responseMessage(model *Model) *AssistantMessage {
	m := &AssistantMessage{Content: []AssistantContentBlock{}, StopReason: StopReasonPending, Timestamp: time.Now().UnixMilli()}
	if model != nil {
		m.Model, m.API, m.Provider = model.ID, model.ProviderMeta.API, model.ProviderID()
	}
	return m
}
func failedStream(ctx context.Context, model *Model, err error) *AssistantMessageEventStream {
	out := NewAssistantMessageEventStream()
	failResponse(ctx, out, responseMessage(model), err)
	return out
}
func failResponse(ctx context.Context, out *AssistantMessageEventStream, m *AssistantMessage, err error) {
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
