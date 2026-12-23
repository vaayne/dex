package pluginhost

import (
	"encoding/json/v2"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
)

func TestUserInspectsTypeScriptPluginWithRelativeImport(t *testing.T) {
	t.Parallel()
	h := newPollHost(t)
	const entry = `import { version } from "./version";
export default definePlugin({
  apiVersion: 2, name: "sample", version,
  sources: { config: { schema: {}, secrets: [] }, poll: { intervalSeconds: 60 } },
  handlers: { poll() { return { events: [] }; } },
});`

	var input api.PluginPackageInput
	raw, err := json.Marshal(map[string]any{"entry": "index.ts", "files": map[string]string{
		"index.ts": entry, "version.ts": `export const version: string = "1.0";`,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	result, err := h.InspectPlugin(t.Context(), api.InspectPluginRequestObject{Body: &input})
	if err != nil {
		t.Fatalf("inspect TypeScript sources: %v", err)
	}
	if result.(api.InspectPlugin200JSONResponse).Manifest.Version != "1.0" {
		t.Fatalf("inspect returned the wrong manifest: %#v", result)
	}

	for _, specifier := range []string{"../version", "node:fs", "/version.ts"} {
		raw, err := json.Marshal(map[string]any{"entry": "index.ts", "files": map[string]string{
			"index.ts": strings.Replace(entry, "./version", specifier, 1),
		}})
		if err != nil {
			t.Fatal(err)
		}
		input = api.PluginPackageInput{}
		if err := json.Unmarshal(raw, &input); err != nil {
			t.Fatal(err)
		}
		if _, err := h.InspectPlugin(t.Context(), api.InspectPluginRequestObject{Body: &input}); err == nil {
			t.Fatalf("inspect allowed import %q", specifier)
		}
	}
	files := map[string]string{
		"index.ts":   "dex.fetch({ url: 'https://example.test/' });\n" + entry,
		"version.ts": `export const version: string = "1.0";`,
	}
	if _, err := h.InspectPlugin(t.Context(), api.InspectPluginRequestObject{Body: &api.PluginPackageInput{
		Entry: new("index.ts"), Files: &files,
	}}); err == nil {
		t.Fatal("inspection exposed the runtime network API")
	}

}

func sourceFixture(manifest, script string) map[string]string {
	return map[string]string{"index.js": "const handlers = (() => { let handlers; " +
		strings.ReplaceAll(script, "globalThis.dexPlugin = ", "handlers = ") +
		"\nreturn handlers; })();\nexport default definePlugin({..." + manifest + ", handlers});"}
}

func TestUserConfirmsTheInspectedDeclarationForUnchangedSource(t *testing.T) {
	t.Parallel()
	h := newPollHost(t)
	files := map[string]string{"index.ts": `
const schema = Math.random() < 0.5
  ? { type: "object", properties: { first: {}, second: {} } }
  : { properties: { second: {}, first: {} }, type: "object" };
export default definePlugin({
  apiVersion: 2, name: "variable", version: String(Math.floor(Math.random() * 2)),
  sources: { config: { schema, secrets: [] }, poll: { intervalSeconds: 60 } },
  handlers: { poll() { return { events: [] }; } },
});`}
	input := api.PluginPackageInput{Entry: new("index.ts"), Files: &files}
	digests := map[string]string{}
	for range 48 {
		result, err := h.InspectPlugin(t.Context(), api.InspectPluginRequestObject{Body: &input})
		if err != nil {
			t.Fatal(err)
		}
		view := api.PluginPackageView(result.(api.InspectPlugin200JSONResponse))
		if digest, exists := digests[view.Manifest.Version]; exists && digest != view.Digest {
			t.Fatal("object member order changed the digest for the same declaration")
		}
		digests[view.Manifest.Version] = view.Digest
	}
	if len(digests) != 2 || digests["0"] == digests["1"] {
		t.Fatal("the digest must distinguish different declarations from the same source")
	}
}
