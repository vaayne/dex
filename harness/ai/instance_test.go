package ai

import (
	"fmt"
	"runtime"
	"testing"
)

func TestUserProviderRegistersOneCatalogSnapshot(t *testing.T) {
	t.Parallel()
	// Each directory generation has one chat model and a disjoint set of audio IDs.
	var c Catalog
	generation := func(name string) *modelsDevSnapshot {
		models := []CatalogModel{{Provider: "demo", ModelID: name, ID: "demo/" + name, ContextWindow: 4096}}
		for i := range 128 {
			id := fmt.Sprintf("%s-audio-%d", name, i)
			models = append(models, CatalogModel{Provider: "demo", ModelID: id, ID: "demo/" + id, Operation: Transcription})
		}
		c.storeSnapshot(modelsDevCacheFile{Models: models})
		return c.snap.Load()
	}
	a, b := generation("first"), generation("second")

	// Publish complete snapshots while the caller builds static registrations.
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			c.snap.Store(a)
			a, b = b, a
			runtime.Gosched()
		}
	}()
	defer func() { close(stop); <-done }()
	p := ProviderConfig{ID: "account", DirectoryID: "demo", API: APIOpenAICompletions}
	for range 100 {
		models := c.Provider(p).GetModels()
		if len(models) != 1 || (models[0].ID != "first" && models[0].ID != "second") || models[0].Capabilities.ContextWindow != 4096 {
			t.Fatalf("mixed directory generations: got %d chat models, want one with its original context window", len(models))
		}
	}
}
