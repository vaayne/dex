package app_test

import (
	"net/http"
	"testing"

	"github.com/vaayne/dex/internal/api"
)

func TestUserEditsAndUninstallsAPluginNamedSource(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	const code = `export default definePlugin({
  apiVersion: 2, name: "source", version: "1",
  sources: { config: { schema: {}, secrets: [] }, webhook: { maxBody: 1024 } },
  handlers: { webhook() { return { response: { status: 204 }, events: [] }; } },
});`
	const file = pluginSettings + "/source/file?path=source.ts"
	var reload api.PluginReloadStatus
	d.must(t, http.MethodPut, file, api.WritePluginSourceJSONBody{Content: code}, &reload, http.StatusOK)
	if reload.Status != "active" || reload.ActiveDigest == nil {
		t.Fatalf("invalid reload response: %+v", reload)
	}

	var source api.PluginSourceFile
	d.must(t, http.MethodGet, file, nil, &source, http.StatusOK)
	if source.Content != code || source.ReadOnly {
		t.Fatalf("invalid managed source: %+v", source)
	}
	d.must(t, http.MethodDelete, pluginSettings+"/source", nil, nil, http.StatusNoContent)
	d.must(t, http.MethodGet, file, nil, nil, http.StatusNotFound)
}

func TestUserEditsAnUploadedPluginDirectory(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	index := `import { body } from "./nested/body";
export default definePlugin({
  apiVersion: 2, name: "upload", version: "1",
  sources: { config: { schema: {}, secrets: [] }, webhook: { maxBody: 1024 } },
  handlers: { webhook() { return { response: { status: 200, body }, events: [] }; } },
});`
	files := map[string]string{"index.ts": index, "nested/body.ts": `export const body = "first";`}
	entry := "index.ts"
	var preview api.PluginPackageView
	d.must(t, http.MethodPost, pluginSettings+"/inspect", api.PluginPackageInput{Entry: &entry, Files: &files}, &preview, http.StatusOK)
	d.must(t, http.MethodPost, pluginSettings, api.InstallPluginJSONBody{
		Entry: &entry, Files: &files, Digest: preview.Digest, Permissions: preview.Permissions,
	}, nil, http.StatusOK)

	const helperPath = pluginSettings + "/source/file?path=upload/nested/body.ts"
	var source api.PluginSourceFile
	d.must(t, http.MethodGet, helperPath, nil, &source, http.StatusOK)
	if source.Content != files["nested/body.ts"] || source.ReadOnly {
		t.Fatalf("uploaded source is not editable: %+v", source)
	}
	var reload api.PluginReloadStatus
	d.must(t, http.MethodPut, helperPath, api.WritePluginSourceJSONBody{Content: `export const body = "next";`}, &reload, http.StatusOK)
	if reload.Status != "active" || reload.ActiveDigest == nil || *reload.ActiveDigest == preview.Digest {
		t.Fatalf("editing an uploaded import did not activate a new version: %+v", reload)
	}
}

func TestUserSavesCompletePluginDirectory(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	const endpoint = pluginSettings + "/batch/source"
	const entry = `export default definePlugin({
  apiVersion: 2, name: "batch", version: "1",
  sources: { config: { schema: {}, secrets: [] }, webhook: { maxBody: 1024 } },
  handlers: { webhook() { return { response: { status: 204 }, events: [] }; } },
});`
	files := map[string]string{"index.ts": "import './old';\n" + entry, "old.ts": "globalThis.example = 1;"}
	var reload api.PluginReloadStatus
	d.must(t, http.MethodPut, endpoint, map[string]any{"files": files}, &reload, http.StatusOK)
	if reload.Status != "active" || reload.ActiveDigest == nil {
		t.Fatalf("complete directory failed to activate: %+v", reload)
	}
	first := *reload.ActiveDigest

	files = map[string]string{"index.ts": "import './new';\n" + entry, "new.ts": "globalThis.example = 2;"}
	d.must(t, http.MethodPut, endpoint, map[string]any{"files": files}, &reload, http.StatusOK)
	if reload.Status != "active" || reload.ActiveDigest == nil || *reload.ActiveDigest == first {
		t.Fatalf("replacing the tree failed to activate: %+v", reload)
	}
	second := *reload.ActiveDigest
	d.must(t, http.MethodGet, pluginSettings+"/source/file?path=batch/old.ts", nil, nil, http.StatusNotFound)

	delete(files, "new.ts")
	d.must(t, http.MethodPut, endpoint, map[string]any{"files": files}, &reload, http.StatusOK)
	if reload.Status != "error" || reload.ActiveDigest == nil || *reload.ActiveDigest != second {
		t.Fatalf("broken replacement did not preserve the active snapshot: %+v", reload)
	}
}
