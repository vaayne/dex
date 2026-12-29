package engine

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/vaayne/dex/harness/ai"
)

const (
	DefaultCustomContextWindow   = ai.DefaultCustomContextWindow
	DefaultCustomMaxOutputTokens = ai.DefaultCustomMaxOutputTokens
	DefaultCustomReasoning       = ai.DefaultCustomReasoning
)

type ModelConfig ai.ModelConfig
type ModelTemplate = ai.ModelTemplate
type CatalogProvider = ai.CatalogProvider
type upstreamModelMeta = ai.UpstreamModel
type modelSpec = ai.CatalogModel

func (c ModelConfig) equal(o ModelConfig) bool {
	return c.ContextWindow == o.ContextWindow && c.MaxOutputTokens == o.MaxOutputTokens && c.Reasoning == o.Reasoning && slices.Equal(c.Input, o.Input)
}

func cloneModelConfigs(src map[string]ModelConfig) map[string]ModelConfig {
	if len(src) == 0 {
		return nil
	}
	out := maps.Clone(src)
	for k, v := range out {
		v.Input = slices.Clone(v.Input)
		out[k] = v
	}
	return out
}

// Keep the registration view used by models.go until built-in registration moves to ai.
type modelsDevStore struct {
	url  string
	snap catalogView
}
type catalogView struct{ *ai.Catalog }
type registrationSnapshot struct {
	byProvider map[string]map[string]modelSpec
}

func (v catalogView) Load() *registrationSnapshot {
	return &registrationSnapshot{byProvider: v.ModelsByProvider()}
}

func newModelsDevStore(dataDir, overrideURL string, fakeModel bool) *modelsDevStore {
	opts := ai.CatalogOptions{SourceURL: overrideURL, Offline: fakeModel && overrideURL == ""}
	if dataDir != "" {
		opts.CachePath = filepath.Join(dataDir, "cache", "models-dev.json")
	}
	url := overrideURL
	if !opts.Offline && url == "" {
		url = ai.DefaultModelsDevURL
	}
	return &modelsDevStore{url: url, snap: catalogView{ai.NewCatalog(opts)}}
}

func (c *Catalog) InitModelsDev(dataDir, overrideURL string, fakeModel bool) {
	c.modelsDev = newModelsDevStore(dataDir, overrideURL, fakeModel)
}

func (c *Catalog) directory() *ai.Catalog {
	if c == nil || c.modelsDev == nil {
		return embeddedCatalog()
	}
	return c.modelsDev.snap.Catalog
}

func (c *Catalog) lookupKnownModel(id string) (modelSpec, bool) {
	return c.directory().LookupKnownModel(id)
}

func (c *Catalog) SearchModelTemplates(query string, limit int) []ModelTemplate {
	return c.directory().SearchModelTemplates(query, limit)
}

func (c *Catalog) resolveCustomModel(p ProviderSettings, id string, upstream *upstreamModelMeta) (*ai.Model, bool) {
	opts := ai.ModelOptions{
		ProviderID: p.ID, DirectoryID: p.DirectoryID, LegacyRoute: p.LegacyRoute,
		API: ai.API(p.API), BaseURL: p.BaseURL, Deployment: p.Connection.Deployment,
		APIVersion: p.Connection.APIVersion, Upstream: upstream,
	}
	if cfg, ok := p.ModelConfigs[id]; ok {
		opts.Override = (*ai.ModelConfig)(&cfg)
	}
	return c.directory().ResolveModel(id, opts)
}

var embeddedCatalog = sync.OnceValue(func() *ai.Catalog {
	return ai.NewCatalog(ai.CatalogOptions{Offline: true})
})

// EmbeddedBuiltinProvider returns the frozen endpoint and offline models for a built-in ID.
func EmbeddedBuiltinProvider(id string) (ProviderSettings, bool) {
	base, protocol, ok := ai.LegacyProvider(id)
	if !ok || base == "" {
		return ProviderSettings{}, false
	}
	out := ProviderSettings{ID: id, Name: id, BaseURL: base, API: string(protocol)}
	if out.API == "anthropic-messages" {
		out.BaseURL = strings.TrimRight(out.BaseURL, "/")
		if !strings.HasSuffix(out.BaseURL, "/v1") {
			out.BaseURL += "/v1"
		}
	}
	cat := embeddedCatalog()
	for modelID := range cat.ModelsByProvider()[id] {
		if modelID != "" && !strings.Contains(modelID, ",") {
			out.Models = append(out.Models, modelID)
		}
	}
	slices.Sort(out.Models)
	out.Models = slices.Compact(out.Models)
	for _, provider := range cat.Directory() {
		if provider.ID == id && provider.Name != "" {
			out.Name = provider.Name
			break
		}
	}
	return out, len(out.Models) != 0
}

// SyncModelsDev updates the models.dev cache when absent or stale and refreshes configured models.
func (c *Catalog) SyncModelsDev(ctx context.Context) {
	if c.modelsDev == nil {
		return
	}
	updated := c.directory().SyncIfStale(ctx)
	c.mu.Lock()
	changed := c.pendingCatalog
	c.pendingCatalog = false
	if updated && !c.closed {
		if len(c.builtins) > 0 {
			c.registerBuiltins(c.builtins)
			changed = true
		}
		for _, r := range c.custom {
			if r.settings.API != "" && r.settings.staticModels() {
				c.Models.SetProvider(c.configuredProvider(r)) //nolint:contextcheck // Static provider has no refresh callback.
				changed = true
			}
		}
	}
	onDone := c.onDiscoveryDone
	c.mu.Unlock()
	if changed && onDone != nil {
		onDone()
	}
}

func ValidateModelConfig(cfg ModelConfig) error { return ai.ValidateModelConfig(ai.ModelConfig(cfg)) }
