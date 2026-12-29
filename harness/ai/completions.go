package ai

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"maps"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

// VercelGatewayRouting selects upstream providers. An explicit empty list
// differs from an omitted preference.
type VercelGatewayRouting struct {
	Only  []string `json:"only,omitzero"`
	Order []string `json:"order,omitzero"`
}

// CompletionsCompat overrides provider defaults on an individual model.
type CompletionsCompat struct {
	OpenRouterRouting                           JSONObject           `json:"openRouterRouting,omitzero"`
	VercelGatewayRouting                        VercelGatewayRouting `json:"vercelGatewayRouting,omitzero"`
	ThinkingFormat                              string
	SupportsReasoningEffort                     *bool
	ThinkingTokenBudgetField                    string // thinking_budget, thinking_token_budget or thinking_budget_tokens
	SupportsThinkingTokenBudget                 bool   // legacy alias for thinking_token_budget
	ChatTemplateArgs                            JSONObject
	ChatTemplateKwargs                          JSONObject
	SupportsStore                               *bool
	SupportsUsageInStreaming                    *bool
	SupportsFinishReason                        *bool
	ZaiToolStream                               *bool
	RequiresToolsWithToolHistory                bool
	SupportsStrictMode                          *bool
	MaxTokensField                              string // max_tokens or max_completion_tokens
	RequiresThinkingAsText                      *bool
	RequiresToolResultName                      bool
	RequiresAssistantAfterToolResult            bool
	RequiresReasoningContentOnAssistantMessages *bool
	SupportsMidConvoSystemMessages              *bool
	SupportsMidConvoToolAdditions               *bool
	CacheControlFormat                          string // "anthropic" or "none"
	SupportsLongCacheRetention                  *bool
	PromptCacheKeyMode                          string // auto (default), enabled or disabled
}

// StreamCompletions uses native output limits, leaving an omitted limit unset.
func (m *Models) StreamCompletions(ctx context.Context, model *Model, request Context, o StreamOptions) *AssistantMessageEventStream {
	if model == nil || model.ProviderMeta.API != APIOpenAICompletions && model.ProviderMeta.API != APIAzureOpenAI {
		return failedStream(ctx, model, fmt.Errorf("expected a chat completions model"))
	}
	o.nativeCompletions = true
	return m.StreamSimple(ctx, model, request, o)
}

// Pi's explicit catalog flags take precedence over provider and URL detection.
// Generic OpenAI compatibility alone does not imply support for strict tools.
func (m *Model) supportsStrictCompletionsTools() bool {
	if override := m.Capabilities.Completions.SupportsStrictMode; override != nil {
		return *override
	}
	switch m.completionCompatProvider() {
	case "ant-ling", "azure", "baseten", "cloudflare-workers-ai", "deepseek", "fireworks",
		"github-copilot", "huggingface", "opencode", "opencode-go", "openrouter",
		"qwen-token-plan", "qwen-token-plan-cn", "qwen-token-plan-individual", "qwen-token-plan-individual-cn",
		"xiaomi", "xiaomi-token-plan-ams", "xiaomi-token-plan-cn", "xiaomi-token-plan-sgp", "zai", "zai-coding-cn":
		return true
	}
	return false
}

func (m *Model) usesMaxTokens() bool {
	if field := m.Capabilities.Completions.MaxTokensField; field != "" {
		return field == "max_tokens"
	}
	switch m.completionCompatProvider() {
	case "ant-ling", "baseten", "cloudflare-ai-gateway", "deepseek", "kimi-coding", "moonshotai", "moonshotai-cn",
		"nvidia", "opencode", "opencode-go", "together", "zai", "zai-coding-cn":
		return true
	}
	base := strings.ToLower(m.ProviderMeta.BaseURL)
	for _, host := range []string{"chutes.ai", "deepseek.com", "api.moonshot.", "gateway.ai.cloudflare.com",
		"api.together.ai", "api.together.xyz", "integrate.api.nvidia.com", "api.ant-ling.com", "api.z.ai", "open.bigmodel.cn"} {
		if strings.Contains(base, host) {
			return true
		}
	}
	return false
}

// Pi combines catalog overrides with provider and base URL detection.
// A custom instance name alone does not identify a service.
func (m *Model) supportsCompletionsStore() bool {
	if override := m.Capabilities.Completions.SupportsStore; override != nil {
		return *override
	}
	switch m.completionCompatProvider() {
	case "ant-ling", "baseten", "cerebras", "cloudflare-ai-gateway", "cloudflare-workers-ai", "deepseek",
		"fireworks", "github-copilot", "kimi-coding", "moonshotai", "moonshotai-cn", "nvidia", "opencode", "opencode-go",
		"qwen-token-plan", "qwen-token-plan-cn", "qwen-token-plan-individual", "qwen-token-plan-individual-cn",
		"together", "xai", "zai", "zai-coding-cn":
		return false
	}
	base := m.ProviderMeta.BaseURL
	for _, part := range []string{"api.z.ai", "open.bigmodel.cn", "api.together.ai", "api.together.xyz", "api.moonshot.",
		"api.cloudflare.com", "gateway.ai.cloudflare.com", "integrate.api.nvidia.com", "api.ant-ling.com", "cerebras.ai",
		"api.x.ai", "chutes.ai", "opencode.ai"} {
		if strings.Contains(base, part) {
			return false
		}
	}
	return !strings.Contains(strings.ToLower(base), "deepseek.com")
}

// The pinned Pi coding plans share these models. The general Z.ai
// directory also lists models that do not carry the tool_stream flag.
func (m *Model) isZaiCodingPlan() bool {
	if m.ProviderMeta.API != APIOpenAICompletions {
		return false
	}
	switch m.ProviderMeta.DirectoryID {
	case "zai", "zai-coding-cn", "zai-coding-plan", "zhipuai-coding-plan":
		return m.ID == "glm-5.3" || m.ID == "glm-5.3-flash" || m.ID == "glm-5.4"
	}
	return false
}

func (m *Model) completionCompatProvider() string {
	if m.isZaiCodingPlan() {
		return "zai"
	}
	return m.ProviderMeta.DirectoryID
}

// Use the original history, before failed turns are dropped and missing results filled.
func (t TranscriptContext) hasToolHistory() bool {
	for _, msg := range t.messages {
		switch v := msg.(type) {
		case ToolResultMessage:
			return true
		case AssistantMessage:
			for _, block := range v.Content {
				if _, ok := block.(ToolCall); ok {
					return true
				}
			}
		}
	}
	return false
}

func completionPayload(source *dto.OpenAIResponsesRequest, m *Model, t TranscriptContext, o StreamOptions, endpoint string) (JSONObject, error) {
	messages, tools, err := completionTranscript(m, t)
	if err != nil {
		return nil, err
	}
	body := JSONObject{"model": source.Model, "stream": *source.Stream, "messages": messages}
	if len(tools) > 0 {
		body["tools"] = tools
		if m.ProviderMeta.API == APIOpenAICompletions && *source.Stream && overrideBool(m.Capabilities.Completions.ZaiToolStream, m.isZaiCodingPlan()) {
			body["tool_stream"] = true
		}
	} else if m.ProviderMeta.API == APIOpenAICompletions && m.Capabilities.Completions.RequiresToolsWithToolHistory && t.hasToolHistory() {
		body["tools"] = []JSONObject{}
	}
	if m.ProviderMeta.API == APIOpenAICompletions && m.supportsCompletionsStore() {
		body["store"] = false
	}
	if *source.Stream && (m.ProviderMeta.API != APIOpenAICompletions || overrideBool(m.Capabilities.Completions.SupportsUsageInStreaming, true)) {
		body["stream_options"] = JSONObject{"include_usage": true}
	}
	if m.ProviderMeta.API != APIOpenAICompletions && source.Reasoning != nil {
		body["reasoning_effort"] = source.Reasoning.Effort
	}
	tokens := o.MaxTokens
	if !o.nativeCompletions {
		tokens = simpleOutputLimit(m, t, o)
	}
	if tokens > 0 {
		if m.usesMaxTokens() {
			body["max_tokens"] = tokens
		} else {
			body["max_completion_tokens"] = tokens
		}
	}
	if m.ProviderMeta.API == APIOpenAICompletions && m.ProviderMeta.Reasoning {
		m.applyCompletionThinking(body, o, tokens)
	}
	if o.Temperature != nil {
		body["temperature"] = *o.Temperature
	}
	if o.ToolChoiceObject != nil {
		body["tool_choice"] = o.ToolChoiceObject
	} else if o.ToolChoice != "" {
		body["tool_choice"] = o.ToolChoice
	}
	applyCompletionCache(m, o, body, messages, tools, endpoint)
	if m.ProviderMeta.API == APIOpenAICompletions {
		compat := m.Capabilities.Completions
		if compat.OpenRouterRouting != nil {
			body["provider"] = compat.OpenRouterRouting
		}
		if gateway := compat.VercelGatewayRouting; gateway.Only != nil || gateway.Order != nil {
			body["providerOptions"] = JSONObject{"gateway": gateway}
		}
	}
	// Sampling parameters are merged last, in model, thinking level, request order.
	for _, params := range []JSONObject{m.SamplingParams, m.SamplingParamsByThinkingLevel[clampReasoningLevel(m, o.Thinking)], o.SamplingParams} {
		for key := range params {
			switch key {
			case "model", "messages", "tools", "stream":
				return nil, fmt.Errorf("invalid sampling parameter %q", key)
			}
		}
		maps.Copy(body, params)
	}
	return body, nil
}

// Capture usage before RelayKit normalizes the response. Its DTO cannot
// distinguish omitted cache counts from explicit zeros across providers.
func normalizeCompletionUsage(u *dto.Usage, usage JSONObject) {
	details, _ := usage["prompt_tokens_details"].(JSONObject)
	d := &u.PromptTokensDetails
	if details["cached_tokens"] == nil {
		if usage["prompt_cache_hit_tokens"] != nil {
			d.CachedTokens = u.PromptCacheHitTokens
		} else if cached, ok := usage["cached_tokens"].(float64); ok {
			d.CachedTokens = int(cached)
		}
	}
	d.CachedCreationTokens = 0
	if u.CompletionTokenDetails.ReasoningTokens == 0 {
		if reasoning, ok := usage["reasoning_tokens"].(float64); ok {
			u.CompletionTokenDetails.ReasoningTokens = int(reasoning)
		}
	}
	input := max(0, u.PromptTokens-d.CachedTokens-d.CacheWriteTokens)
	u.TotalTokens = input + u.CompletionTokens + d.CachedTokens + d.CacheWriteTokens
}

// Decode only the usage object twice so JSON replies retain the same raw
// cache fields as streaming events without buffering the full response.
func unmarshalCompletionUsage(raw []byte, u *dto.Usage) error {
	if err := json.Unmarshal(raw, u); err != nil {
		return err
	}
	var usage JSONObject
	if err := json.Unmarshal(raw, &usage); err != nil {
		return err
	}
	normalizeCompletionUsage(u, usage)
	return nil
}

// Pin service routes independently of refreshable catalog data. A compatibility
// override can enable the feature but cannot authorize a new destination.
var completionCacheBases = map[string]string{
	"openai":      "https://api.openai.com/v1",
	"opencode":    "https://opencode.ai/inference/openai/v1",
	"opencode-go": "https://opencode.ai/inference/go/openai/v1",
	"openrouter":  "https://openrouter.ai/api/v1",
}

func completionCacheKey(m *Model, endpoint, session string, long bool) string {
	service, instance := m.ProviderMeta.DirectoryID, m.ProviderID()
	if session == "" || instance == "" || m.ProviderMeta.API != APIOpenAICompletions {
		return ""
	}
	switch m.Capabilities.Completions.PromptCacheKeyMode {
	case "", "auto":
		if service != "openai" && !long {
			return ""
		}
	case "enabled":
	default:
		return ""
	}
	base := completionCacheBases[service]
	if base == "" || strings.TrimSuffix(m.ProviderMeta.BaseURL, "/") != base || endpoint != base+"/chat/completions" {
		return ""
	}

	// Length prefixes preserve boundaries even when IDs contain separators.
	data := []byte("dex:completions:prompt-cache-key:v1\x00")
	for _, part := range []string{service, instance, session} {
		data = binary.BigEndian.AppendUint64(data, uint64(len(part)))
		data = append(data, part...)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
