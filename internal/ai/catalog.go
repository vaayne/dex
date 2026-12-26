package ai

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
)

type BuiltinModel struct {
	Provider, ID, DisplayName      string
	ContextWindow, MaxOutputTokens int
	Capabilities                   []string
	Reasoning                      bool
	MaxThinking                    ThinkingLevel
	ThinkingLevelMap               ThinkingLevelMap
}

func (m BuiltinModel) ToCapabilities() ModelCapabilities {
	return ModelCapabilities{ContextWindow: m.ContextWindow, MaxOutputTokens: m.MaxOutputTokens, MaxThinking: m.MaxThinking,
		SupportsImages: hasImage(m.Capabilities), SupportsToolUse: true}
}
func hasImage(capabilities []string) bool {
	return slices.Contains(capabilities, ModelInputImage)
}

var GeneratedModels = []BuiltinModel{
	{Provider: "anthropic", ID: "claude-sonnet-4-6", DisplayName: "Claude Sonnet 4.6", ContextWindow: 200000, MaxOutputTokens: 64000, Capabilities: []string{"text", "image"}, Reasoning: true},
	{Provider: "anthropic", ID: "claude-opus-4-6", DisplayName: "Claude Opus 4.6", ContextWindow: 200000, MaxOutputTokens: 128000, Capabilities: []string{"text", "image"}, Reasoning: true},
	{Provider: "anthropic", ID: "claude-haiku-4-5", DisplayName: "Claude Haiku 4.5", ContextWindow: 200000, MaxOutputTokens: 64000, Capabilities: []string{"text", "image"}, Reasoning: true},
	{Provider: "openai", ID: "gpt-5.2", DisplayName: "GPT-5.2", ContextWindow: 400000, MaxOutputTokens: 128000, Capabilities: []string{"text", "image"}, Reasoning: true, MaxThinking: ThinkingLevelXHigh},
	{Provider: "openai", ID: "gpt-5-mini", DisplayName: "GPT-5 mini", ContextWindow: 400000, MaxOutputTokens: 128000, Capabilities: []string{"text", "image"}, Reasoning: true},
	{Provider: "openai", ID: "gpt-4.1", DisplayName: "GPT-4.1", ContextWindow: 1047576, MaxOutputTokens: 32768, Capabilities: []string{"text", "image"}},
	{Provider: "amazon-bedrock", ID: "us.anthropic.claude-sonnet-4-6", DisplayName: "Claude Sonnet 4.6 (US)", ContextWindow: 200000, MaxOutputTokens: 64000, Capabilities: []string{"text", "image"}, Reasoning: true},
	{Provider: "deepseek", ID: "deepseek-chat", DisplayName: "DeepSeek Chat", ContextWindow: 128000, MaxOutputTokens: 8192, Capabilities: []string{"text"}},
	{Provider: "deepseek", ID: "deepseek-reasoner", DisplayName: "DeepSeek Reasoner", ContextWindow: 128000, MaxOutputTokens: 64000, Capabilities: []string{"text"}, Reasoning: true},
}

type builtinProvider struct {
	id, name, base, key string
	api                 API
}

var builtins = []builtinProvider{
	{id: "anthropic", name: "Anthropic", base: "https://api.anthropic.com/v1", key: "ANTHROPIC_API_KEY", api: APIAnthropicMessages},
	{id: "openai", name: "OpenAI", base: "https://api.openai.com/v1", key: "OPENAI_API_KEY", api: APIOpenAIResponses},
	{id: "amazon-bedrock", name: "Amazon Bedrock", key: "AWS_BEARER_TOKEN_BEDROCK", api: APIBedrockConverseStream},
	{id: "deepseek", name: "DeepSeek", base: "https://api.deepseek.com", key: "DEEPSEEK_API_KEY", api: APIOpenAICompletions},
}

func GetBuiltinModels(id string) []*Model {
	var provider builtinProvider
	for _, candidate := range builtins {
		if candidate.id == id {
			provider = candidate
			break
		}
	}
	var models []*Model
	for _, builtin := range GeneratedModels {
		if builtin.Provider != id {
			continue
		}
		models = append(models, &Model{ID: builtin.ID, DisplayName: builtin.DisplayName, Input: append([]string(nil), builtin.Capabilities...),
			ProviderMeta: ProviderMetadata{ProviderID: id, BaseURL: provider.base, API: provider.api, Reasoning: builtin.Reasoning},
			Capabilities: builtin.ToCapabilities(), ThinkingLevelMap: maps.Clone(builtin.ThinkingLevelMap)})
	}
	return models
}

func BuiltinModels(options CreateModelsOptions) *Models {
	models := CreateModels(options)
	for _, provider := range builtins {
		stream, _ := NewOptionalAPIProvider(provider.api, Model{})
		auth := &APIKeyAuth{Name: provider.name, Resolve: func(ctx context.Context, input APIKeyAuthInput) (*AuthResult, error) {
			key, found := input.Env(provider.key)
			if credential := input.Credential; credential != nil && credential.Key != "" {
				return &AuthResult{Auth: ModelAuth{APIKey: credential.Key}, Env: credential.Env, Source: "stored credential"}, nil
			}
			if found && key != "" {
				return &AuthResult{Auth: ModelAuth{APIKey: key}, Source: provider.key}, nil
			}
			if provider.api == APIBedrockConverseStream {
				env := make(map[string]string)
				for _, key := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_REGION", "AWS_DEFAULT_REGION"} {
					if value, ok := input.Env(key); ok {
						env[key] = value
					}
				}
				if env["AWS_ACCESS_KEY_ID"] != "" && env["AWS_SECRET_ACCESS_KEY"] != "" {
					return &AuthResult{Env: env, Source: "AWS access keys"}, nil
				}
			}
			return nil, ctx.Err()
		}}
		models.SetProvider(CreateProvider(CreateProviderOptions{ID: provider.id, Name: new(provider.name), BaseURL: provider.base,
			API: stream, Auth: ProviderAuth{APIKey: auth}, Models: GetBuiltinModels(provider.id)}))
	}
	return models
}

func NewOptionalAPIProvider(api API, model Model) (*ProviderStreams, error) {
	switch cmp.Or(api, model.ProviderMeta.API) {
	case APIOpenAICompletions:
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
