// Package ai embeds the built-in model catalog derived from @earendil-works/pi-ai@1.9.1
// (MIT License, Copyright (c) 2026 Earendil Inc.).
//
// Regenerate catalog.json from internal/dexoar/node_modules/@earendil-works/pi-ai:
//
//	node internal/ai/catalog_gen.mjs
//
// Included protocols: openai-responses, openai-completions, anthropic-messages,
// bedrock-converse-stream (37 providers, 1549 models, including 7 legacy compatibility IDs).
// Excluded upstream providers/protocols (not implemented in native Go runtime):
// google (google-generative-ai), google-ai-ultra (google-interactions),
// google-vertex (google-vertex), mistral (mistral-conversations),
// openai-codex (openai-codex-responses), radius (pi-messages),
// azure (azure-openai-responses subset), opencode/opencode-go (google-generative-ai subset).
package ai

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"sync"
)

//go:embed catalog.json
var catalogJSON []byte

type BuiltinModel struct {
	Provider         string           `json:"provider"`
	ID               string           `json:"id"`
	DisplayName      string           `json:"displayName"`
	API              API              `json:"api,omitempty"`
	BaseURL          string           `json:"baseUrl,omitempty"`
	ContextWindow    int              `json:"contextWindow"`
	MaxOutputTokens  int              `json:"maxOutputTokens"`
	Capabilities     []string         `json:"capabilities"`
	Reasoning        bool             `json:"reasoning,omitempty"`
	MaxThinking      ThinkingLevel    `json:"maxThinking,omitempty"`
	ThinkingLevelMap ThinkingLevelMap `json:"thinkingLevelMap,omitempty"`
}

func (m BuiltinModel) ToCapabilities() ModelCapabilities {
	return ModelCapabilities{ContextWindow: m.ContextWindow, MaxOutputTokens: m.MaxOutputTokens, MaxThinking: m.MaxThinking,
		SupportsImages: hasImage(m.Capabilities), SupportsToolUse: true}
}

func hasImage(capabilities []string) bool {
	return slices.Contains(capabilities, ModelInputImage)
}

type builtinProvider struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Base   string `json:"baseUrl"`
	EnvKey string `json:"envKey"`
	API    API    `json:"api"`
}

type embeddedCatalog struct {
	Providers []builtinProvider `json:"providers"`
	Models    []BuiltinModel    `json:"models"`
}

var (
	catalogOnce     sync.Once
	catalogData     embeddedCatalog
	catalogByID     map[string]builtinProvider
	GeneratedModels []BuiltinModel
)

func loadCatalog() {
	catalogOnce.Do(func() {
		if err := json.Unmarshal(catalogJSON, &catalogData); err != nil {
			panic(fmt.Sprintf("decode embedded model catalog: %v", err))
		}
		catalogByID = make(map[string]builtinProvider, len(catalogData.Providers))
		for _, provider := range catalogData.Providers {
			catalogByID[provider.ID] = provider
		}
		GeneratedModels = catalogData.Models
	})
}

func init() {
	loadCatalog()
}

func GetBuiltinModels(id string) []*Model {
	loadCatalog()
	provider := catalogByID[id]
	var models []*Model
	for _, builtin := range catalogData.Models {
		if builtin.Provider != id {
			continue
		}
		api := cmp.Or(builtin.API, provider.API)
		base := cmp.Or(builtin.BaseURL, provider.Base)
		models = append(models, &Model{
			ID:          builtin.ID,
			DisplayName: builtin.DisplayName,
			Input:       append([]string(nil), builtin.Capabilities...),
			ProviderMeta: ProviderMetadata{
				ProviderID: id,
				BaseURL:    base,
				API:        api,
				Reasoning:  builtin.Reasoning,
			},
			Capabilities:     builtin.ToCapabilities(),
			ThinkingLevelMap: maps.Clone(builtin.ThinkingLevelMap),
		})
	}
	return models
}

func dynamicProviderStreams(defaultAPI API) *ProviderStreams {
	dispatch := func(ctx context.Context, model *Model, t TranscriptContext, o StreamOptions) (*AssistantMessageEventStream, error) {
		var api API
		if model != nil {
			api = model.ProviderMeta.API
		}
		streams, err := NewOptionalAPIProvider(cmp.Or(api, defaultAPI), Model{})
		if err != nil {
			return nil, err
		}
		return streams.StreamSimple(ctx, model, t, o)
	}
	return &ProviderStreams{Stream: dispatch, StreamSimple: dispatch}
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

func collectExtraEnv(input APIKeyAuthInput, providerID string, api API) map[string]string {
	var env map[string]string
	if input.Credential != nil && len(input.Credential.Env) > 0 {
		env = maps.Clone(input.Credential.Env)
	}
	for _, key := range providerExtraEnvKeys(providerID, api) {
		if env[key] != "" {
			continue
		}
		if value, ok := input.Env(key); ok && value != "" {
			if env == nil {
				env = make(map[string]string)
			}
			env[key] = value
		}
	}
	return env
}

func BuiltinModels(options CreateModelsOptions) *Models {
	loadCatalog()
	models := CreateModels(options)
	for _, provider := range catalogData.Providers {
		p := provider
		stream := dynamicProviderStreams(p.API)
		auth := &APIKeyAuth{Name: p.Name, Resolve: func(ctx context.Context, input APIKeyAuthInput) (*AuthResult, error) {
			extraEnv := collectExtraEnv(input, p.ID, p.API)
			if credential := input.Credential; credential != nil && credential.Key != "" {
				return &AuthResult{Auth: ModelAuth{APIKey: credential.Key}, Env: extraEnv, Source: "stored credential"}, nil
			}
			if p.EnvKey != "" {
				if key, found := input.Env(p.EnvKey); found && key != "" {
					return &AuthResult{Auth: ModelAuth{APIKey: key}, Env: extraEnv, Source: p.EnvKey}, nil
				}
			}
			if p.API == APIBedrockConverseStream {
				env := maps.Clone(extraEnv)
				if env == nil {
					env = make(map[string]string)
				}
				for _, key := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_REGION", "AWS_DEFAULT_REGION"} {
					if value, ok := input.Env(key); ok && value != "" {
						env[key] = value
					}
				}
				if env["AWS_ACCESS_KEY_ID"] != "" && env["AWS_SECRET_ACCESS_KEY"] != "" {
					return &AuthResult{Env: env, Source: "AWS access keys"}, nil
				}
			}
			return nil, ctx.Err()
		}}
		models.SetProvider(CreateProvider(CreateProviderOptions{
			ID:      p.ID,
			Name:    new(p.Name),
			BaseURL: p.Base,
			API:     stream,
			Auth:    ProviderAuth{APIKey: auth},
			Models:  GetBuiltinModels(p.ID),
		}))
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
