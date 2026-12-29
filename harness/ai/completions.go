package ai

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"maps"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

// CompletionsCompat overrides provider defaults on an individual model.
type CompletionsCompat struct {
	SupportsStrictMode                          *bool
	MaxTokensField                              string // max_tokens or max_completion_tokens
	RequiresThinkingAsText                      *bool
	RequiresReasoningContentOnAssistantMessages *bool
	SupportsMidConvoSystemMessages              *bool
	SupportsMidConvoToolAdditions               *bool
	CacheControlFormat                          string // "anthropic" or "none"
	SupportsLongCacheRetention                  *bool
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
	switch m.ProviderMeta.DirectoryID {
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
	switch cmp.Or(m.ProviderMeta.DirectoryID, m.ProviderID()) {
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

func completionPayload(source *dto.OpenAIResponsesRequest, m *Model, t TranscriptContext, o StreamOptions) (JSONObject, error) {
	messages, tools, err := completionTranscript(m, t)
	if err != nil {
		return nil, err
	}
	body := JSONObject{"model": source.Model, "stream": *source.Stream, "messages": messages}
	if len(tools) > 0 {
		body["tools"] = tools
	}
	if *source.Stream {
		body["stream_options"] = JSONObject{"include_usage": true}
	}
	if source.Reasoning != nil {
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
	if o.Temperature != nil {
		body["temperature"] = *o.Temperature
	}
	if o.ToolChoiceObject != nil {
		body["tool_choice"] = o.ToolChoiceObject
	} else if o.ToolChoice != "" {
		body["tool_choice"] = o.ToolChoice
	}
	applyCompletionCache(m, o, body, messages, tools)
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
