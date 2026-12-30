package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserToolModelCatalog(t *testing.T) {
	t.Parallel()
	// Given the normal offline baseline before the first refresh.
	dir := t.TempDir()
	c := &Catalog{modelsDev: newModelsDevStore(dir, "", false)}
	if _, ok := any(c.directory()).(interface {
		MediaModelDeclarations(string) map[string]ai.Operation
	}); ok {
		if got := c.MediaModels("openai")["gpt-image-2"].Operation; got != ai.ImageGenerationAndEdit {
			t.Fatalf("bundled operation: %q", got)
		}
	}
	// When a v5 disk snapshot replaces it, missing records can be filtered declarations.
	if err := os.MkdirAll(filepath.Join(dir, "cache"), 0700); err != nil {
		t.Fatal(err)
	}
	const legacy = `{"version":5,"fetchedAt":2000000000000,"providers":[{"id":"openai"}],"models":[{"provider":"openai","modelId":"chat","id":"openai/chat","contextWindow":4096}]}`
	if err := os.WriteFile(filepath.Join(dir, "cache", "models-dev.json"), []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	// Then no source can grant a preset from that incomplete snapshot.
	for _, source := range []string{"", "https://example.invalid"} {
		for _, fake := range []bool{false, true} {
			loaded := &Catalog{modelsDev: newModelsDevStore(dir, source, fake)}
			if _, ok := loaded.directory().Models("openai")["chat"]; !ok {
				t.Fatal("legacy snapshot was not loaded")
			}
			if got := loaded.MediaModels("openai"); len(got) != 0 {
				t.Fatalf("legacy presets: %v", got)
			}
		}
	}
}
