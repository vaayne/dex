package engine

import "github.com/vaayne/dex/harness/ai"

type ProviderConnection = ai.ProviderConnection
type ProviderProtocol = ai.ProviderProtocol

func (c *Catalog) Directory() []CatalogProvider { return c.directory().Directory() }

// ListDirectoryModels uses the same local defaults as a configured instance.
// The editor saves the entire row even when only one capability changes.
func (c *Catalog) ListDirectoryModels(id, api string) []ListedModel {
	models := c.directory().Provider(ai.ProviderConfig{ID: id, DirectoryID: id, API: ai.API(api)}).GetModels()
	list := make([]ListedModel, 0, len(models))
	for _, m := range models {
		caps := m.Capabilities
		if caps.ContextWindow > 0 {
			caps.MaxOutputTokens = min(caps.MaxOutputTokens, caps.ContextWindow)
		}
		list = append(list, ListedModel{ID: m.ID, Name: m.DisplayName, ContextWindow: caps.ContextWindow, MaxOutputTokens: caps.MaxOutputTokens,
			Reasoning: m.ProviderMeta.Reasoning, SupportsImages: caps.SupportsImages, Matched: true})
	}
	return list
}
