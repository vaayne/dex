package engine

import (
	"maps"
	"slices"

	"github.com/vaayne/dex/harness/ai"
)

func directoryProtocol(p CatalogProvider) CatalogProvider {
	switch p.Package {
	case "@ai-sdk/openai-compatible", "@ai-sdk/cerebras":
		p.API = "openai-completions"
	case "@ai-sdk/openai", "@ai-sdk/xai":
		p.API = "openai-responses"
		if p.BaseURL == "" && p.ID == "openai" {
			p.BaseURL = "https://api.openai.com/v1"
		}
	case "@ai-sdk/anthropic":
		p.API = "anthropic-messages"
		if p.BaseURL == "" && p.ID == "anthropic" {
			p.BaseURL = "https://api.anthropic.com/v1"
		}
	case "@openrouter/ai-sdk-provider":
		p.API = "openai-completions"
	case "@ai-sdk/azure":
		p.API = "azure-openai"
	case "ai-gateway-provider":
		if p.ID == "cloudflare-ai-gateway" {
			p.API = "openai-completions"
		}
	case "@ai-sdk/amazon-bedrock":
		p.API = "bedrock-converse-stream"
	case "@ai-sdk/groq":
		p.API = "openai-completions"
		if p.BaseURL == "" {
			p.BaseURL = "https://api.groq.com/openai/v1"
		}
	}
	if p.BaseURL == "" && p.API != "azure-openai" && p.API != "bedrock-converse-stream" && p.ID != "cloudflare-ai-gateway" {
		if base, api, ok := ai.LegacyProvider(p.ID); ok && p.API != "" && p.API == string(api) {
			p.BaseURL = base
		} else {
			p.API = ""
		}
	}
	return p
}

// ProviderConnection contains the non-secret settings for a provider connection.
type ProviderConnection struct {
	Region      string `json:"region,omitempty"`
	AccessKeyID string `json:"accessKeyId,omitempty"`
	Deployment  string `json:"deployment,omitempty"`
	APIVersion  string `json:"apiVersion,omitempty"`
	AccountID   string `json:"accountId,omitempty"`
	GatewayID   string `json:"gatewayId,omitempty"`
	Resource    string `json:"resource,omitempty"`
}

func (c *Catalog) directoryModels(id string) map[string]modelSpec {
	if id != "" && c.modelsDev != nil {
		if snap := c.modelsDev.snap.Load(); snap != nil {
			return snap.byProvider[id]
		}
	}
	return nil
}

// ListDirectoryModels reads local model metadata without authenticating to the provider.
func (c *Catalog) ListDirectoryModels(id string) []ListedModel {
	models := c.directoryModels(id)
	list := make([]ListedModel, 0, len(models))
	for _, key := range slices.Sorted(maps.Keys(models)) {
		m := models[key]
		list = append(list, ListedModel{ID: key, Name: m.Name, ContextWindow: m.ContextWindow, MaxOutputTokens: m.MaxOutputTokens,
			Reasoning: m.Reasoning, SupportsImages: slices.Contains(m.Input, ai.ModelInputImage), Matched: true})
	}
	return list
}
