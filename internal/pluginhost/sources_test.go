package pluginhost

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/plugins/rss"
)

func TestUserPreviewsAndDeletesASourceWhileKeepingHistory(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()
	req := api.GetSourceSessionRequestObject{SourceId: h.source.Id}
	h.feed.set(1, `{"events":[`+item("a", "1")+`],"cursor":{"page":2}}`)

	// Given a Source with an available poll page, preview returns data without recording it.
	resp, err := h.PreviewSource(ctx, api.PreviewSourceRequestObject(req))
	if err != nil {
		t.Fatal(err)
	}
	if data := resp.(api.PreviewSource200JSONResponse); len(data.Events) != 1 || h.events() != 0 || h.cursor() != "" {
		t.Fatalf("preview changed intake state or omitted data: %+v", data)
	}

	// When normal intake records the page and the Owner deletes the Source.
	h.PollDue(ctx)
	original, err := h.SourceSession(ctx, req.SourceId)
	if err != nil || original.SessionId == 0 || original.ReadOnly {
		t.Fatalf("want an active Event Session, got %+v, %v", original, err)
	}
	h.must(h.DeleteSource(ctx, api.DeleteSourceRequestObject(req)))

	// Then the same Session and the event history remain readable.
	deleted, err := h.SourceSession(ctx, req.SourceId)
	if err != nil || deleted.SessionId != original.SessionId || !deleted.ReadOnly {
		t.Fatalf("want the same read-only Event Session, got %+v, %v", deleted, err)
	}
	page, err := h.ListSourceEvents(ctx, api.ListSourceEventsRequestObject{SourceId: req.SourceId})
	if err != nil {
		t.Fatal(err)
	}
	if got := page.(api.ListSourceEvents200JSONResponse); len(got.Events) != 1 || got.Events[0].ChangeKey != "change:a" {
		t.Fatalf("want the retained event, got %+v", got)
	}
	if secrets, err := h.sourceSecrets(ctx, req.SourceId); err != nil || len(secrets) != 0 {
		t.Fatalf("deleted Source still has credentials, or could not verify deletion: %v", err)
	}
}

func TestUserWebhookVerifiesSignatureUsingOnlyACredentialHandle(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()
	const secret = "synthetic-feed-token"
	const body = `{"note":"synthetic"}`
	h.install(`{"apiVersion":2,"name":"feed","version":"2.0.0","sources":{
		"config":{"schema":{"type":"object"},"secrets":["token"]},
		"webhook":{"maxBody":1024},"poll":{"intervalSeconds":60}}}`,
		`globalThis.dexPlugin = {
			poll() { return {events: []}; },
			async webhook(req) {
				if (req.secrets !== undefined || req.credentials.token !== "token") throw Error("secret leaked");
				const valid = await dex.verifyHmac({credential: req.credentials.token, base64: req.bodyBase64, signature: req.headers["x-signature"][0]});
				return valid ? {response: {status: 204}, receiptKey: "delivery", events: [`+item("hook", "1")+`]} :
					{response: {status: 401}, events: []};
			}
		};`)
	deliver := func(signature string) int {
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/hooks/sources/"+h.source.Id, strings.NewReader(body))
		r.SetPathValue("id", h.source.Id)
		r.Header.Set("X-Signature", signature)
		w := httptest.NewRecorder()
		h.ServeWebhook(w, r)
		return w.Code
	}

	// Given an incorrect signature, no event is recorded.
	if got := deliver("sha256=" + strings.Repeat("0", 64)); got != http.StatusUnauthorized || h.events() != 0 {
		t.Fatalf("want 401 and zero events, got %d and %d events", got, h.events())
	}

	// When the sender signs the same payload with the configured credential.
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(body))
	signature := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	for range 2 {
		if got := deliver(signature); got != http.StatusNoContent {
			t.Fatalf("want signed delivery accepted, got %d", got)
		}
	}
	// Then a retry leaves a single event.
	if n := h.events(); n != 1 {
		t.Fatalf("want one event after retry, got %d", n)
	}
}

func TestUserConfirmsAnExpandedModuleBeforeItResumes(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()
	old, err := h.q.GetInstalledPlugin(ctx, "feed")
	if err != nil {
		t.Fatal(err)
	}
	manifest := `{"apiVersion":2,"name":"feed","version":"2.0.0","sources":{
		"config":{"schema":{"type":"object"},"secrets":["token","newToken"]},
		"fetch":{"origins":["` + h.feed.srv.URL + `"]},"webhook":{"maxBody":1024},"poll":{"intervalSeconds":60}},
		"tools":{"config":{"schema":{"type":"object"},"secrets":["token"]},
		"definitions":[{"name":"read","description":"Read an item.","parameters":{"type":"object"}}]}}`
	h.install(manifest, strings.Replace(feedScript, "async poll(req)", "tools: { read() { return {content: 'ok'}; } }, async poll(req)", 1))
	row, err := h.q.GetInstalledPlugin(ctx, "feed")
	if err != nil {
		t.Fatal(err)
	}
	if row.SourcesEnabled != 0 || row.ToolsEnabled != 0 {
		t.Fatal("expanded or newly installed module became enabled")
	}

	// A confirmation for the previous digest cannot reactivate the changed Source.
	enable := api.SetPluginModuleEnabledRequestObject{
		Name: "feed", Module: "sources", Body: &api.PluginModuleEnableInput{Enabled: true, Digest: old.Digest},
	}
	if _, err := h.SetPluginModuleEnabled(ctx, enable); !errors.Is(err, ErrConflict) {
		t.Fatalf("want stale confirmation refused, got %v", err)
	}
	enable.Body.Digest = row.Digest
	h.must(h.SetPluginModuleEnabled(ctx, enable))
	h.must(h.SetPluginToolsSecret(ctx, api.SetPluginToolsSecretRequestObject{
		Name: "feed", Secret: "token", Body: &api.PluginSecretInput{Value: new("synthetic-tools-credential")},
	}))

	// A credential with the same name in Tools cannot replace the Source credential.
	h.feed.before = func(r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer synthetic-feed-token" {
			t.Error("poll did not use its subscription credential")
		}
	}
	h.feed.set(1, `{"events":[`+item("a", "1")+`]}`)
	h.PollDue(ctx)
	if h.events() != 1 {
		t.Fatalf("confirmed Source did not collect, got %d events", h.events())
	}
}

func TestUserRSSSubscriptionRecordsOnlyItemsAfterTheBaseline(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()
	pkg, err := (Builtin{Manifest: rss.Manifest, Script: rss.Script}).zip()
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := unpack(pkg)
	if err != nil {
		t.Fatal(err)
	}
	h.builtins["rss"] = bundle
	confirmed, err := h.InspectPlugin(ctx, api.InspectPluginRequestObject{Body: &api.PluginPackageInput{Builtin: new("rss")}})
	if err != nil {
		t.Fatal(err)
	}
	view := confirmed.(api.InspectPlugin200JSONResponse)
	h.must(h.InstallPlugin(ctx, api.InstallPluginRequestObject{Body: &api.InstallPluginJSONRequestBody{
		Builtin: new("rss"), Digest: view.Digest, Permissions: view.Permissions,
	}}))
	h.must(h.SetPluginModuleEnabled(ctx, api.SetPluginModuleEnabledRequestObject{
		Name: "rss", Module: "sources", Body: &api.PluginModuleEnableInput{Enabled: true, Digest: view.Digest},
	}))
	created, err := h.CreateSource(ctx, api.CreateSourceRequestObject{Body: &api.CreateSourceInput{
		Plugin: "rss", BotId: "default", Name: "RSS", Enabled: true, Config: api.PluginConfig{"url": h.feed.srv.URL + "/page/1"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	h.source = api.Source(created.(api.CreateSource201JSONResponse))

	// Given an RSS feed with an existing item, the first scheduled read only saves the baseline.
	h.feed.set(1, `<rss version="2.0"><channel><item><guid>old</guid><title>Old story</title></item></channel></rss>`)
	h.PollDue(ctx)
	if h.cursor() == "" || h.events() != 0 || h.lastError() != "" {
		t.Fatalf("want a saved baseline without events, cursor %q, events %d, error %s", h.cursor(), h.events(), h.lastError())
	}

	// When the HTTPS subscription publishes one more item, only that item is recorded.
	h.feed.set(1, `<rss version="2.0"><channel><item><guid>old</guid><title>Old story</title></item><item><guid>new</guid><title>New story</title></item></channel></rss>`)
	h.clock = h.clock.Add(5 * time.Minute)
	h.PollDue(ctx)
	page, err := h.ListSourceEvents(ctx, api.ListSourceEventsRequestObject{SourceId: h.source.Id})
	if err != nil {
		t.Fatal(err)
	}
	events := page.(api.ListSourceEvents200JSONResponse).Events
	if len(events) != 1 || events[0].Title == nil || *events[0].Title != "New story" {
		t.Fatalf("want only the new RSS item, got %+v", events)
	}
}
