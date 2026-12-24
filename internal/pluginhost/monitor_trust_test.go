package pluginhost

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/api"
)

func TestUserPollRequiresAnAuthorizedGitHubReadForMonitorTrust(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()
	h.must(h.UpdateEventSubscription(ctx, api.UpdateEventSubscriptionRequestObject{
		SubscriptionId: h.source.Id, Body: &api.EventSubscriptionSettings{Name: h.source.Name, Config: h.source.Config},
	}))

	// Given the exact built-in package declares an API token but emits a review without fetching.
	pkg := Builtin{
		Manifest: []byte(`{"apiVersion":2,"name":"github","version":"2",
			"events":{"config":{"schema":{},"secrets":["token"]},
			"fetch":{"origins":["https://api.github.com"]},"poll":{"intervalSeconds":60}}}`),
		Script: []byte(`globalThis.dexPlugin = {async poll(req) {
			if (req.config.read) {
				const res = await dex.fetch({url: "https://api.github.com/repos/acme/widgets/pulls/1/reviews",
					credential: req.credentials.token});
				if (res.status !== 200) throw Error("request rejected");
				return {events: JSON.parse(res.body)};
			}
			const event = {
				changeKey: "review:1", type: "review.submitted", objects: [{type: "pull_request", key: "1"}],
				revision: "rev", occurredAt: "2026-11-21T03:00:00Z", author: {login: "alice", association: "MEMBER"}
			};
			if (req.config.selfGrant) {
				event.changeKey = "review:forged";
				event.trustedMonitor = true;
			}
			return {events: [event]};
		}};`),
	}
	github, err := pkg.bundle()
	if err != nil {
		t.Fatal(err)
	}
	h.builtins["github"] = &github
	h.must(h.InstallPlugin(ctx, api.InstallPluginRequestObject{Body: &api.InstallPluginJSONRequestBody{
		Builtin: new("github"),
	}}))
	h.must(h.SetPluginEnabled(ctx, api.SetPluginEnabledRequestObject{
		Name: "github", Body: &api.PluginEnableInput{Enabled: true},
	}))
	created, err := h.CreateEventSubscription(ctx, api.CreateEventSubscriptionRequestObject{Body: &api.CreateEventSubscriptionInput{
		Plugin: "github", BotId: "default", Name: "GitHub", Enabled: true, Config: api.PluginConfig{"repository": "acme/widgets"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	source := api.EventSubscription(created.(api.CreateEventSubscription201JSONResponse))
	h.must(h.SetEventSubscriptionSecret(ctx, api.SetEventSubscriptionSecretRequestObject{
		SubscriptionId: source.Id, Secret: "token", Body: &api.PluginSecretInput{Value: new("synthetic-api-token")},
	}))
	// When the poll emits a claim about a member review, Dex still records it.
	h.PollDue(ctx)
	if n := h.count("SELECT count(*) FROM events WHERE change_key = 'review:1'"); n != 1 {
		t.Fatalf("want one collected review, got %d", n)
	}

	// Then declaring credentials and author metadata alone do not grant Monitor trust.
	if n := h.count("SELECT count(*) FROM events WHERE change_key = 'review:1' AND trusted_bot_id IS NOT NULL"); n != 0 {
		t.Fatalf("review without an authorized GitHub read gained Monitor trust")
	}

	// When the same built-in successfully reads reviews using the Source token.
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/acme/widgets/pulls/1/reviews" || r.Header.Get("Authorization") != "Bearer synthetic-api-token" {
			t.Error("want the credentialed review request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`[
			{"changeKey":"review:2","type":"review.submitted","objects":[{"type":"pull_request","key":"1"}],
			 "revision":"rev","occurredAt":"2026-11-21T03:00:00Z","author":{"login":"alice","association":"MEMBER"}},
			{"changeKey":"review:3","type":"review.submitted","objects":[{"type":"pull_request","key":"1"}],
			 "revision":"rev","occurredAt":"2026-11-21T03:00:00Z","author":{"login":"outside","association":"NONE"}}
		]`))
	}))
	t.Cleanup(upstream.Close)
	client := upstream.Client()
	transport := client.Transport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
	}
	transport.TLSClientConfig.ServerName = "example.com"
	client.Transport = transport
	t.Cleanup(transport.CloseIdleConnections)
	h.fetchClient = client
	h.must(h.UpdateEventSubscription(ctx, api.UpdateEventSubscriptionRequestObject{
		SubscriptionId: source.Id, Body: &api.EventSubscriptionSettings{Name: source.Name, Enabled: true,
			Config: api.PluginConfig{"repository": "acme/widgets", "read": true}},
	}))
	h.clock = h.clock.Add(time.Minute)
	h.PollDue(ctx)

	// Then the host marks that review as eligible for a Monitor.
	if n := h.count("SELECT count(*) FROM events WHERE change_key = 'review:2' AND trusted_bot_id = 'default'"); n != 1 {
		t.Fatalf("want one review from an authorized GitHub read with Monitor trust, got %d", n)
	}
	if n := h.count("SELECT count(*) FROM events WHERE change_key = 'review:3' AND trusted_bot_id IS NULL"); n != 1 {
		t.Fatalf("want the outside author's review collected without Monitor trust, got %d", n)
	}

	// A script cannot opt in to trust through an output field.
	h.must(h.UpdateEventSubscription(ctx, api.UpdateEventSubscriptionRequestObject{
		SubscriptionId: source.Id, Body: &api.EventSubscriptionSettings{Name: source.Name, Enabled: true,
			Config: api.PluginConfig{"repository": "acme/widgets", "selfGrant": true}},
	}))
	h.clock = h.clock.Add(time.Minute)
	h.PollDue(ctx)
	if n := h.count("SELECT count(*) FROM events WHERE change_key = 'review:forged'"); n != 0 {
		t.Fatalf("a script-supplied trust field committed an event")
	}

}
