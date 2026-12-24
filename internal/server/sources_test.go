package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
	"github.com/vaayne/dex/internal/pluginhost"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

func TestUserSourceSettingsRequireOwnerAccessAndWebhookUsesItsOwnRoute(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := sqlc.New(conn).CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: "test", Name: "Test", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	builtin := pluginhost.Builtin{
		Manifest: []byte(`{"apiVersion":2,"name":"test","version":"2","sources":{"config":{"schema":{},"secrets":[]},"webhook":{"maxBody":1024}}}`),
		Script:   []byte(`globalThis.dexPlugin = { webhook() { return {response: {status: 204}, events: []}; } };`),
	}
	host, err := pluginhost.New(t.Context(), conn, event.New(conn, nil), vaulttest.Open(t, conn, dir), dir, []pluginhost.Builtin{builtin}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })

	// Given an installed Source with a webhook, use the actual HTTP router.
	pkg, err := host.InspectPlugin(ctx, api.InspectPluginRequestObject{Body: &api.PluginPackageInput{Builtin: new("test")}})
	if err != nil {
		t.Fatal(err)
	}
	view := pkg.(api.InspectPlugin200JSONResponse)
	_, err = host.InstallPlugin(ctx, api.InstallPluginRequestObject{Body: &api.InstallPluginJSONRequestBody{
		Builtin: new("test"), Digest: view.Digest, Permissions: view.Permissions,
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = host.SetPluginModuleEnabled(ctx, api.SetPluginModuleEnabledRequestObject{
		Name: "test", Module: "sources", Body: &api.PluginModuleEnableInput{Enabled: true, Digest: view.Digest},
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := host.CreateSource(ctx, api.CreateSourceRequestObject{Body: &api.CreateSourceInput{
		Plugin: "test", BotId: "test", Name: "Test Source", Enabled: true, Config: api.PluginConfig{},
	}})
	if err != nil {
		t.Fatal(err)
	}
	id := source.(api.CreateSource201JSONResponse).Id
	const owner = "synthetic-owner"
	router := New(Config{PluginHost: host, Token: owner})

	// Settings require Owner access. Webhook delivery goes to the Source handler.
	for _, route := range []struct {
		method, path, token string
		want                int
	}{
		{http.MethodGet, "/api/settings/sources/" + id, "", http.StatusUnauthorized},
		{http.MethodGet, "/api/settings/sources/" + id, owner, http.StatusOK},
		{http.MethodPost, "/hooks/sources/" + id, "", http.StatusNoContent},
		{http.MethodPost, "/hooks/" + id, "", http.StatusNotFound},
	} {
		r := httptest.NewRequestWithContext(ctx, route.method, route.path, nil)
		if route.token != "" {
			r.Header.Set("Authorization", "Bearer "+route.token)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != route.want {
			t.Errorf("%s %s: got %d, want %d", route.method, route.path, w.Code, route.want)
		}
	}
}
