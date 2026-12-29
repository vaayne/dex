package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
	"github.com/vaayne/dex/internal/pluginhost"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

func TestUserEventSettingsRequireOwnerAccessAndWebhookUsesItsOwnRoute(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	const owner = "synthetic-owner"
	if err := account.InitializeInstallation(ctx, conn, owner); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)
	if _, err := q.SaveAccountProvider(ctx, sqlc.SaveAccountProviderParams{
		ID: "fixture", OwnerID: "owner", Name: "Fixture", Api: "openai-completions",
		BaseUrl: "https://provider.example", Models: "fixture", CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.UpdateBotSettings(ctx, sqlc.UpdateBotSettingsParams{
		ID: "default", Name: "Test", ModelProvider: "fixture", ModelID: "fixture",
	}); err != nil {
		t.Fatal(err)
	}
	builtin := pluginhost.Builtin{
		Manifest: []byte(`{"apiVersion":2,"name":"webhook","version":"2","events":{"config":{"schema":{},"secrets":[]},"webhook":{"maxBody":1024}}}`),
		Script:   []byte(`globalThis.dexPlugin = { webhook() { return {response: {status: 204}, events: []}; } };`),
	}
	auth := &event.AccountAuthorization{
		Pin: func(ctx context.Context, q *sqlc.Queries, user, bot string) (string, error) {
			return account.PinTaskDelivery(ctx, q, sqlc.Session{UserID: user, BotID: bot})
		},
		Check: account.CheckEventGrant, Denied: account.ErrDenied,
	}
	events := event.New(conn, nil)
	events.Account = auth
	host, err := pluginhost.NewAccountEvents(ctx, conn, events, vaulttest.Open(t, conn, dir), dir, []pluginhost.Builtin{builtin}, nil, auth)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })

	// Given an installed subscription with a webhook, use the actual HTTP router.
	_, err = host.InstallPlugin(ctx, api.InstallPluginRequestObject{Body: &api.PluginPackageInput{Builtin: new("webhook")}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = host.SetPluginEnabled(ctx, api.SetPluginEnabledRequestObject{
		Name: "webhook", Body: &api.PluginEnableInput{Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	subscription, err := host.CreateEventSubscription(ctx, api.CreateEventSubscriptionRequestObject{Body: &api.CreateEventSubscriptionInput{
		Plugin: "webhook", BotId: "default", Name: "Test subscription", Enabled: true, Config: api.PluginConfig{},
	}})
	if err != nil {
		t.Fatal(err)
	}
	id := subscription.(api.CreateEventSubscription201JSONResponse).Id
	router := New(Config{AccountDB: conn, PluginHost: host, Events: events, Sessions: session.New(conn, nil, time.Now, nil, nil)})

	// Settings require Owner access. Webhook delivery goes to the subscription handler.
	for _, route := range []struct {
		method, path, token string
		want                int
	}{
		{http.MethodGet, "/api/settings/events/" + id, "", http.StatusUnauthorized},
		{http.MethodGet, "/api/settings/events/" + id, owner, http.StatusOK},
		{http.MethodPost, "/hooks/events/" + id, "", http.StatusNoContent},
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
