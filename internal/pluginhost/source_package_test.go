package pluginhost

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
)

func TestUserInstallsTypeScriptPluginWithRelativeImport(t *testing.T) {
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
	result, err := h.InstallPlugin(t.Context(), api.InstallPluginRequestObject{Body: &input})
	if err != nil {
		t.Fatalf("install TypeScript sources: %v", err)
	}
	if result.(api.InstallPlugin200JSONResponse).Manifest.Version != "1.0" {
		t.Fatalf("install returned the wrong manifest: %#v", result)
	}

	// A valid relative path can exceed the limit after the plugin name is added.
	(*input.Files)["index.ts"] = entry + "\n"
	(*input.Files)[strings.Repeat("x", 235)+".ts"] = ""
	if _, err := h.InstallPlugin(t.Context(), api.InstallPluginRequestObject{Body: &input}); err == nil {
		t.Fatal("accepted oversized installed path")
	}
	if body, err := os.ReadFile(filepath.Join(h.sourceDir, "sample", "index.ts")); err != nil || string(body) != entry {
		t.Fatalf("failed update lost installed source: %v", err)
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
		if _, err := h.InstallPlugin(t.Context(), api.InstallPluginRequestObject{Body: &input}); err == nil {
			t.Fatalf("install allowed import %q", specifier)
		}
	}
	files := map[string]string{
		"index.ts":   "dex.fetch({ url: 'https://example.test/' });\n" + entry,
		"version.ts": `export const version: string = "1.0";`,
	}
	if _, err := h.InstallPlugin(t.Context(), api.InstallPluginRequestObject{Body: &api.PluginPackageInput{
		Entry: new("index.ts"), Files: &files,
	}}); err == nil {
		t.Fatal("compilation exposed the runtime network API")
	}

}

func sourceFixture(manifest, script string) map[string]string {
	return map[string]string{"index.js": "const handlers = (() => { let handlers; " +
		strings.ReplaceAll(script, "globalThis.dexPlugin = ", "handlers = ") +
		"\nreturn handlers; })();\nexport default definePlugin({..." + manifest + ", handlers});"}
}
