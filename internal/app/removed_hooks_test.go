package app_test

import (
	"net/http"
	"testing"
)

func TestUserCannotInstallLegacyHookPackages(t *testing.T) {
	t.Parallel()
	// Given plugin sources with a v1 Task hook.
	d := startDex(t, t.TempDir(), "")
	const manifest = `{"apiVersion":1,"name":"audit","version":"1","config":{"schema":{"type":"object"},"secrets":[]},
"trigger":{"webhook":{"maxBody":1024},"objects":["item"],"events":{}},"hooks":["task.changed"]}`
	files := pluginSourceFixture(manifest, `globalThis.dexPlugin = { webhook() { return { response: { status: 204 }, events: [] }; }, hooks: { "task.changed"() {} } };`)

	// When the Owner inspects it.
	status, _ := d.call(t, http.MethodPost, "/api/settings/plugins/inspect", map[string]any{"entry": "index.js", "files": files})

	// Then Dex rejects it before installation.
	if status != http.StatusBadRequest {
		t.Fatalf("inspect legacy package: got %d, want 400", status)
	}
}
