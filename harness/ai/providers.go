// Package ai implements model streams and provider authentication.
package ai

import (
	"context"
	"fmt"
	"strings"
)

// Provider endpoints and credential names from pi-ai 1.9.1 (MIT, Earendil Inc.).
// A provider has no models until the caller supplies IDs.
type builtinProvider struct {
	ID, Name, Base, EnvKey string
	API                    API
}

var providers = []builtinProvider{
	{"amazon-bedrock", "Amazon Bedrock", "", "AWS_BEARER_TOKEN_BEDROCK", "bedrock-converse-stream"},
	{"ant-ling", "ant-ling", "https://api.ant-ling.com/v1", "ANT_LING_API_KEY", "openai-completions"},
	{"anthropic", "Anthropic", "https://api.anthropic.com", "ANTHROPIC_API_KEY", "anthropic-messages"},
	{"azure", "azure", "", "AZURE_OPENAI_API_KEY", "openai-completions"},
	{"baseten", "baseten", "https://inference.baseten.co/v1", "BASETEN_API_KEY", "openai-completions"},
	{"cerebras", "cerebras", "https://api.cerebras.ai/v1", "CEREBRAS_API_KEY", "openai-completions"},
	{"cloudflare-ai-gateway", "cloudflare-ai-gateway", "https://gateway.ai.cloudflare.com/v1/{CLOUDFLARE_ACCOUNT_ID}/{CLOUDFLARE_GATEWAY_ID}/anthropic", "CLOUDFLARE_AI_GATEWAY_API_KEY", "anthropic-messages"},
	{"cloudflare-workers-ai", "cloudflare-workers-ai", "https://api.cloudflare.com/client/v4/accounts/{CLOUDFLARE_ACCOUNT_ID}/ai/v1", "CLOUDFLARE_API_TOKEN", "openai-completions"},
	{"deepseek", "DeepSeek", "https://api.deepseek.com", "DEEPSEEK_API_KEY", "openai-completions"},
	{"fireworks", "fireworks", "https://api.fireworks.ai/inference", "FIREWORKS_API_KEY", "anthropic-messages"},
	{"github-copilot", "github-copilot", "https://api.individual.githubcopilot.com", "GITHUB_TOKEN", "anthropic-messages"},
	{"google", "Google", googleBaseURL, "GEMINI_API_KEY", APIGoogleGenerativeAI},
	{"groq", "groq", "https://api.groq.com/openai/v1", "GROQ_API_KEY", "openai-completions"},
	{"huggingface", "huggingface", "https://router.huggingface.co/v1", "HF_TOKEN", "openai-completions"},
	{"kimi-coding", "kimi-coding", "https://api.kimi.com/coding/v1", "KIMI_API_KEY", "openai-completions"},
	{"meta", "meta", "https://api.meta.ai/v1", "META_API_KEY", "openai-responses"},
	{"minimax", "minimax", "https://api.minimax.io/anthropic", "MINIMAX_API_KEY", "anthropic-messages"},
	{"minimax-cn", "minimax-cn", "https://api.minimaxi.com/anthropic", "MINIMAX_CN_API_KEY", "anthropic-messages"},
	{"moonshotai", "moonshotai", "https://api.moonshot.ai/v1", "MOONSHOT_API_KEY", "openai-completions"},
	{"moonshotai-cn", "moonshotai-cn", "https://api.moonshot.cn/v1", "MOONSHOT_CN_API_KEY", "openai-completions"},
	{"nvidia", "nvidia", "https://integrate.api.nvidia.com/v1", "NVIDIA_API_KEY", "openai-completions"},
	{"openai", "OpenAI", "https://api.openai.com/v1", "OPENAI_API_KEY", "openai-responses"},
	{"opencode", "opencode", "https://opencode.ai/inference/anthropic", "OPENCODE_API_KEY", "anthropic-messages"},
	{"opencode-go", "opencode-go", "https://opencode.ai/inference/go/anthropic", "OPENCODE_API_KEY", "anthropic-messages"},
	{"openrouter", "OpenRouter", "https://openrouter.ai/api", "OPENROUTER_API_KEY", "anthropic-messages"},
	{"qwen-token-plan", "qwen-token-plan", "https://token-plan.maas.qwencloudapi.com/compatible-mode/v1", "DASHSCOPE_API_KEY", "openai-completions"},
	{"qwen-token-plan-cn", "qwen-token-plan-cn", "https://token-plan.maas.qianwenaiapi.com/compatible-mode/v1", "DASHSCOPE_API_KEY", "openai-completions"},
	{"qwen-token-plan-individual", "qwen-token-plan-individual", "https://token-plan.maas.qwencloudapi.com/compatible-mode/v1", "DASHSCOPE_API_KEY", "openai-completions"},
	{"qwen-token-plan-individual-cn", "qwen-token-plan-individual-cn", "https://token-plan.maas.qianwenaiapi.com/compatible-mode/v1", "DASHSCOPE_API_KEY", "openai-completions"},
	{"together", "together", "https://api.together.ai/v1", "TOGETHER_API_KEY", "openai-completions"},
	{"vercel-ai-gateway", "vercel-ai-gateway", "https://ai-gateway.vercel.sh", "AI_GATEWAY_API_KEY", "anthropic-messages"},
	{"xai", "xAI", "https://api.x.ai/v1", "XAI_API_KEY", "openai-responses"},
	{"xiaomi", "xiaomi", "https://api.xiaomimimo.com/v1", "XIAOMI_API_KEY", "openai-completions"},
	{"xiaomi-token-plan-ams", "xiaomi-token-plan-ams", "https://token-plan-ams.xiaomimimo.com/v1", "XIAOMI_API_KEY", "openai-completions"},
	{"xiaomi-token-plan-cn", "xiaomi-token-plan-cn", "https://token-plan-cn.xiaomimimo.com/v1", "XIAOMI_API_KEY", "openai-completions"},
	{"xiaomi-token-plan-sgp", "xiaomi-token-plan-sgp", "https://token-plan-sgp.xiaomimimo.com/v1", "XIAOMI_API_KEY", "openai-completions"},
	{"zai", "zai", "https://api.z.ai/api/coding/paas/v4", "ZAI_API_KEY", "openai-completions"},
	{"zai-coding-cn", "zai-coding-cn", "https://open.bigmodel.cn/api/coding/paas/v4", "ZAI_API_KEY", "openai-completions"},
}

// Gateways can expose different wire protocols on different paths.
func (p builtinProvider) baseModel(id string) *Model {
	api, base := p.API, p.Base
	claude := strings.HasPrefix(id, "claude-") || strings.HasPrefix(strings.TrimPrefix(id, "~"), "anthropic/claude-")
	gpt := strings.HasPrefix(id, "gpt-")
	switch p.ID {
	case "fireworks":
		if strings.Contains(id, "/glm-") || strings.Contains(id, "/kimi-k") {
			api, base = APIOpenAICompletions, base+"/v1"
		}
	case "openrouter":
		if !claude || strings.HasSuffix(id, ":batch") {
			api, base = APIOpenAICompletions, base+"/v1"
		}
	case "opencode", "opencode-go":
		messages := claude || strings.HasSuffix(id, "-plus") && strings.HasPrefix(id, "qwen") || id == "qwen3.8-flash"
		if p.ID == "opencode-go" {
			messages = claude || strings.HasPrefix(id, "qwen") || id == "minimax-m3" || id == "minimax-m4"
		}
		if openCodeGoogleModel(p.ID, id) {
			api, base = APIGoogleGenerativeAI, strings.TrimSuffix(base, "/anthropic")+"/google/v1beta"
		} else if !messages {
			base = strings.TrimSuffix(base, "/anthropic") + "/openai/v1"
			api = APIOpenAICompletions
			if gpt || strings.HasPrefix(id, "grok-") || strings.HasPrefix(id, "muse-") || strings.HasPrefix(id, "subq-") {
				api = APIOpenAIResponses
			}
		}
	case "github-copilot":
		if gpt || strings.HasPrefix(id, "grok-") || strings.HasPrefix(id, "mai-code-") {
			api = APIOpenAIResponses
		} else if !claude {
			api = APIOpenAICompletions
		}
	case "cloudflare-ai-gateway":
		if !claude {
			base = strings.TrimSuffix(base, "/anthropic")
			if gpt || strings.HasPrefix(id, "o3") || strings.HasPrefix(id, "o4-") {
				api, base = APIOpenAIResponses, base+"/openai"
			} else {
				api, base = APIOpenAICompletions, base+"/compat"
			}
		}
	}
	m := &Model{
		ID: id, DisplayName: id, Input: []string{ModelInputText},
		ProviderMeta: ProviderMetadata{ProviderID: p.ID, DirectoryID: p.ID, BaseURL: base, API: api},
		Capabilities: ModelCapabilities{SupportsToolUse: true, ContextWindow: 272000, MaxOutputTokens: 65536},
	}
	if claude || strings.HasPrefix(id, "gpt-5.") || strings.Contains(id, "anthropic.claude-") {
		m.Input = append(m.Input, ModelInputImage)
		m.Capabilities.SupportsImages = true
	}
	switch {
	case api == APIOpenAIResponses && strings.HasPrefix(id, "gpt-5."):
		m.ThinkingLevelMap = ThinkingLevelMap{ThinkingOff: new("none"), ThinkingMinimal: nil}
		m.Capabilities.MaxThinking = ThinkingLevelXHigh
	case api == APIBedrockConverseStream && strings.Contains(id, "moonshotai.kimi-k3.1"):
		m.ThinkingLevelMap = ThinkingLevelMap{ThinkingOff: new("none"), ThinkingMinimal: nil, ThinkingLow: new("low"), ThinkingMedium: new("medium"), ThinkingHigh: new("high"), ThinkingXHigh: new("xhigh"), ThinkingMax: new("max")}
		m.Capabilities.MaxThinking = ThinkingLevelMax
	case gpt || claude || api == APIBedrockConverseStream:
		m.Capabilities.MaxThinking = ThinkingLevelHigh
	}
	m.ProviderMeta.Reasoning = m.Capabilities.MaxThinking != ""
	if api == APIGoogleGenerativeAI {
		m.Input = append(m.Input, ModelInputImage)
		m.Capabilities.SupportsImages = true
		m.setReasoning(true, ThinkingLevelHigh, nil)
	}
	return m
}

// Built-ins can be registered without a catalog. Apply protocol defaults
// after any available metadata and before the caller configures the model.
func (p builtinProvider) model(id string, specs map[string]CatalogModel) *Model {
	m := p.baseModel(id)
	spec, known := specs[id]
	if known {
		spec.apply(m)
	}
	m.applyCompletionDefaults(known, specs != nil)
	return m
}

// LegacyProvider returns the frozen defaults used by settings clients that still send an empty API.
func LegacyProvider(id string) (base string, api API, ok bool) {
	for _, p := range providers {
		if p.ID == id {
			return p.Base, p.API, true
		}
	}
	return "", "", false
}

// LegacyProviderModel preserves model-specific routes for migrated instances.
func LegacyProviderModel(route, base string, api API, id string) *Model {
	return (builtinProvider{ID: route, Base: base, API: api}).model(id, nil)
}

func StreamProvider(ctx context.Context, model *Model, t TranscriptContext, o StreamOptions) (*AssistantMessageEventStream, error) {
	stream, err := ProviderStream(model.ProviderMeta.API)
	if err != nil {
		return nil, err
	}
	return stream(ctx, model, t, o)
}

func providerExtraEnvKeys(providerID string, api API) []string {
	switch providerID {
	case "azure":
		return []string{"AZURE_OPENAI_BASE_URL", "AZURE_OPENAI_RESOURCE_NAME"}
	case "cloudflare-ai-gateway":
		return []string{"CLOUDFLARE_ACCOUNT_ID", "CLOUDFLARE_GATEWAY_ID"}
	case "cloudflare-workers-ai":
		return []string{"CLOUDFLARE_ACCOUNT_ID"}
	}
	if api == APIBedrockConverseStream {
		return []string{"AWS_REGION", "AWS_DEFAULT_REGION"}
	}
	return nil
}

type AuthResult struct {
	APIKey, Source string
	Env            map[string]string
}

func collectExtraEnv(lookup func(string) (string, bool), providerID string, api API) map[string]string {
	var env map[string]string
	for _, key := range providerExtraEnvKeys(providerID, api) {
		if value, ok := lookup(key); ok && value != "" {
			if env == nil {
				env = make(map[string]string)
			}
			env[key] = value
		}
	}
	return env
}

// RegisterProviders uses only the supplied credentials and environment.
func RegisterProviders(models *Models, ids map[string][]string, keys map[string]string, lookup func(string) (string, bool), configure func(*Model)) {
	registerProviders(models, ids, keys, lookup, nil, configure)
}

func registerProviders(models *Models, ids map[string][]string, keys map[string]string, lookup func(string) (string, bool), catalog map[string]map[string]CatalogModel, configure func(*Model)) {
	for _, p := range providers {
		if _, ok := ids[p.ID]; ids != nil && !ok {
			continue
		}
		var configured []*Model
		for _, id := range ids[p.ID] {
			if catalog[p.ID][id].Operation != "" {
				continue
			}
			model := p.model(id, catalog[p.ID])
			if configure != nil {
				configure(model)
			}
			configured = append(configured, model)
		}
		key := keys[p.ID]
		auth := func() *AuthResult {
			extraEnv := collectExtraEnv(lookup, p.ID, p.API)
			if key != "" {
				return &AuthResult{APIKey: key, Env: extraEnv, Source: "settings"}
			}
			if p.EnvKey != "" {
				if key, found := lookup(p.EnvKey); found && key != "" {
					return &AuthResult{APIKey: key, Env: extraEnv, Source: p.EnvKey}
				}
			}
			if p.API == APIBedrockConverseStream {
				env := extraEnv
				if env == nil {
					env = make(map[string]string)
				}
				for _, key := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"} {
					if value, ok := lookup(key); ok && value != "" {
						env[key] = value
					}
				}
				if env["AWS_ACCESS_KEY_ID"] != "" && env["AWS_SECRET_ACCESS_KEY"] != "" {
					return &AuthResult{Env: env, Source: "AWS access keys"}
				}
			}
			return nil
		}
		models.SetProvider(CreateProvider(CreateProviderOptions{
			ID:      p.ID,
			Name:    p.Name,
			BaseURL: p.Base,
			API:     StreamProvider,
			Auth:    auth,
			Models:  configured,
		}))
	}
}

func ProviderStream(api API) (ModelsStreamFunction, error) {
	switch api {
	case APIGoogleGenerativeAI:
		return GoogleGenerativeAIAPI(), nil
	case APIOpenAICompletions, APIAzureOpenAI:
		return OpenAICompletionsAPI(), nil
	case APIOpenAIResponses:
		return OpenAIResponsesAPI(), nil
	case APIAnthropicMessages:
		return AnthropicMessagesAPI(), nil
	case APIBedrockConverseStream:
		return BedrockConverseStreamAPI(), nil
	default:
		return nil, fmt.Errorf("unsupported provider API %q", api)
	}
}
