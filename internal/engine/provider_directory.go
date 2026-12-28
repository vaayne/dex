package engine

import (
	"maps"
	"slices"

	"github.com/vaayne/dex/harness/ai"
)

type ProviderConnection = ai.ProviderConnection
type ProviderProtocol = ai.ProviderProtocol

func (c *Catalog) directoryModels(id string) map[string]modelSpec {
	return c.directory().Models(id)
}

func (c *Catalog) Directory() []CatalogProvider { return c.directory().Directory() }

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
