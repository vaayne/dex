package pluginhost

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/plugins"
)

func TestUserPreviewsAndDeletesAnEventSubscriptionWhileKeepingHistory(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()
	req := api.GetEventSubscriptionSessionRequestObject{SubscriptionId: h.source.Id}
	h.feed.set(1, `{"events":[`+item("a", "1")+`],"cursor":{"page":2}}`)

	// Given a subscription with an available poll page, preview returns data without recording it.
	resp, err := h.PreviewEventSubscription(ctx, api.PreviewEventSubscriptionRequestObject(req))
	if err != nil {
		t.Fatal(err)
	}
	if data := resp.(api.PreviewEventSubscription200JSONResponse); len(data.Events) != 1 || h.events() != 0 || h.cursor() != "" {
		t.Fatalf("preview changed intake state or omitted data: %+v", data)
	}

	// When normal intake records the page and the Owner deletes the subscription.
	h.PollDue(ctx)
	original, err := h.EventSubscriptionSession(ctx, req.SubscriptionId)
	if err != nil || original.SessionId == 0 || original.ReadOnly {
		t.Fatalf("want an active Event Session, got %+v, %v", original, err)
	}
	h.must(h.DeleteEventSubscription(ctx, api.DeleteEventSubscriptionRequestObject(req)))

	// Then the same Session and the event history remain readable.
	deleted, err := h.EventSubscriptionSession(ctx, req.SubscriptionId)
	if err != nil || deleted.SessionId != original.SessionId || !deleted.ReadOnly {
		t.Fatalf("want the same read-only Event Session, got %+v, %v", deleted, err)
	}
	page, err := h.ListEventDeliveries(ctx, api.ListEventDeliveriesRequestObject{SubscriptionId: req.SubscriptionId})
	if err != nil {
		t.Fatal(err)
	}
	if got := page.(api.ListEventDeliveries200JSONResponse); len(got.Events) != 1 || got.Events[0].ChangeKey != "change:a" {
		t.Fatalf("want the retained event, got %+v", got)
	}
	if secrets, err := h.subscriptionSecrets(ctx, req.SubscriptionId); err != nil || len(secrets) != 0 {
		t.Fatalf("deleted subscription still has credentials, or could not verify deletion: %v", err)
	}
}

func TestSubscriptionDeleteKeepsWriterAfterReading(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()
	writer, err := h.conn.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	if _, err := writer.ExecContext(ctx, "PRAGMA busy_timeout = 0"); err != nil {
		t.Fatal(err)
	}
	update := func() error {
		_, err := writer.ExecContext(ctx, "UPDATE bots SET name = 'Concurrent update' WHERE id = 'default'")
		return err
	}
	err = h.commitWithCredentials(ctx, map[string]*string{credentialName(h.source.Id): nil}, func(q *sqlc.Queries) error {
		if err := h.checkSubscriptionWrite(ctx, q, h.source.Id); err != nil {
			return err
		}
		if err := update(); err != nil && !strings.Contains(err.Error(), "SQLITE_BUSY") {
			return err
		}
		return affected(q.DeleteEventSubscription(ctx, h.source.Id))
	})
	if err != nil {
		t.Fatalf("delete after concurrent write attempt: %v", err)
	}
	if err := update(); err != nil {
		t.Fatalf("write after delete commits: %v", err)
	}
	if _, err := h.userSubscription(ctx, h.q, h.source.Id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted subscription lookup: %v", err)
	}
	if secrets, err := h.subscriptionSecrets(ctx, h.source.Id); err != nil || len(secrets) != 0 {
		t.Fatalf("credential not deleted: %v", err)
	}
}

func TestUserWebhookVerifiesSignatureUsingOnlyACredentialHandle(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()
	const secret = "synthetic-feed-token"
	const body = `{"note":"synthetic"}`
	h.install(`{"apiVersion":2,"name":"feed","version":"2.0.0","events":{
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
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/hooks/events/"+h.source.Id, strings.NewReader(body))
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

func TestUserKeepsSubscriptionCredentialsSeparateAfterReload(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()

	manifest := `{"apiVersion":2,"name":"feed","version":"2.0.0","events":{
		"config":{"schema":{"type":"object"},"secrets":["token","newToken"]},
		"fetch":{"origins":["` + h.feed.srv.URL + `"]},"webhook":{"maxBody":1024},"poll":{"intervalSeconds":60}},
		"tools":{"config":{"schema":{"type":"object"},"secrets":["token"]},
		"definitions":[{"name":"read","description":"Read an item.","parameters":{"type":"object"}}]}}`
	h.install(manifest, strings.Replace(feedScript, "async poll(req)", "tools: { read() { return {content: 'ok'}; } }, async poll(req)", 1))

	h.must(h.SetPluginToolsSecret(ctx, api.SetPluginToolsSecretRequestObject{
		Name: "feed", Secret: "token", Body: &api.PluginSecretInput{Value: new("synthetic-tools-credential")},
	}))

	// A credential with the same name in Tools cannot replace the subscription credential.
	h.feed.before = func(r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer synthetic-feed-token" {
			t.Error("poll did not use its subscription credential")
		}
	}
	h.feed.set(1, `{"events":[`+item("a", "1")+`]}`)
	h.PollDue(ctx)
	if h.events() != 1 {
		t.Fatalf("reloaded subscription did not collect, got %d events", h.events())
	}
}

func TestUserRSSSubscriptionRecordsOnlyItemsAfterTheBaseline(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()
	compiled, err := h.compileSource(ctx, "rss.ts", map[string]string{"rss.ts": string(plugins.Source("rss"))})
	if err != nil {
		t.Fatal(err)
	}
	h.builtins["rss"] = &compiled
	h.must(h.InstallPlugin(ctx, api.InstallPluginRequestObject{Body: &api.PluginPackageInput{Builtin: new("rss")}}))
	h.must(h.SetPluginEnabled(ctx, api.SetPluginEnabledRequestObject{
		Name: "rss", Body: &api.PluginEnableInput{Enabled: true},
	}))
	created, err := h.CreateEventSubscription(ctx, api.CreateEventSubscriptionRequestObject{Body: &api.CreateEventSubscriptionInput{
		Plugin: "rss", BotId: "default", Name: "RSS", Enabled: true, Config: api.PluginConfig{"url": h.feed.srv.URL + "/page/1"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	h.source = api.EventSubscription(created.(api.CreateEventSubscription201JSONResponse))

	// Given an RSS feed with an existing item, the first scheduled read only saves the baseline.
	h.feed.set(1, `<rss version="2.0"><channel><item><guid>old</guid><title>Old story</title><content>Archived text</content></item></channel></rss>`)
	h.PollDue(ctx)
	if h.cursor() == "" || h.events() != 0 || h.lastError() != "" {
		t.Fatalf("want a saved baseline without events, cursor %q, events %d, error %s", h.cursor(), h.events(), h.lastError())
	}
	if rows, err := h.q.SearchArchive(ctx, sqlc.SearchArchiveParams{Bot: "default", Source: h.source.Id}); err != nil || len(rows) != 1 {
		t.Fatalf("missing archived baseline: %v %v", rows, err)
	}

	// A pre-archive database has only the cursor.
	if _, err := h.conn.ExecContext(ctx, "DELETE FROM subscription_articles WHERE subscription_id=?", h.source.Id); err != nil {
		t.Fatal(err)
	}
	cursor := h.cursor()
	h.clock = h.clock.Add(5 * time.Minute)
	h.PollDue(ctx)
	if n, err := h.q.ArticleCount(ctx, h.source.Id); err != nil || n != 1 || h.cursor() != cursor || h.events() != 0 {
		t.Fatalf("backfill changed progress or missed the article: %d %v", n, err)
	}

	// When Dex restarts, load RSS from the embedded package and keep its existing subscription.
	previous := h.Service
	h.must(nil, previous.Close())
	restarted, err := New(ctx, h.conn, previous.events, previous.vault, filepath.Dir(previous.sourceDir), DefaultBuiltins(), h.feed.srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	h.must(nil, restarted.StartSources(ctx))
	h.Service = restarted
	h.now = func() time.Time { return h.clock }
	subscription, err := h.EventSubscription(ctx, h.source.Id)
	if err != nil || subscription.SessionId != h.source.SessionId || !subscription.Enabled {
		t.Fatalf("RSS subscription did not survive restart: %+v, %v", subscription, err)
	}

	// Then a new article is delivered using the saved baseline.
	h.feed.set(1, `<rss version="2.0"><channel><item><guid>old</guid><title>Old story</title></item><item><guid>new</guid><title>New story</title></item></channel></rss>`)
	h.clock = h.clock.Add(5 * time.Minute)
	h.PollDue(ctx)
	page, err := h.ListEventDeliveries(ctx, api.ListEventDeliveriesRequestObject{SubscriptionId: h.source.Id})
	if err != nil {
		t.Fatal(err)
	}
	events := page.(api.ListEventDeliveries200JSONResponse).Events
	if len(events) != 1 || events[0].Title == nil || *events[0].Title != "New story" {
		t.Fatalf("want only the new RSS item, got %+v", events)
	}
}

func TestEventCreationRespectsPluginState(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()
	disable := func(name string) {
		h.must(h.SetPluginEnabled(ctx, api.SetPluginEnabledRequestObject{Name: name, Body: &api.PluginEnableInput{Enabled: false}}))
	}
	disable("feed")
	input := &api.CreateEventSubscriptionInput{Plugin: "feed", BotId: "default", Name: "Updates", Config: api.PluginConfig{}, Enabled: true}
	create := func() error {
		_, err := h.CreateEventSubscription(ctx, api.CreateEventSubscriptionRequestObject{Body: input})
		return err
	}
	if create() == nil {
		t.Fatal("accepted a disabled custom plugin")
	}
	compiled, err := h.compileSource(ctx, "rss.ts", map[string]string{"rss.ts": string(plugins.Source("rss"))})
	if err != nil {
		t.Fatal(err)
	}
	h.builtins["rss"] = &compiled
	input.Plugin = "rss"
	input.Config = api.PluginConfig{"url": h.feed.srv.URL + "/page/1"}
	input.ActivateBuiltin = new(true)
	first, err := h.CreateEventSubscription(ctx, api.CreateEventSubscriptionRequestObject{Body: input})
	if err != nil {
		t.Fatal(err)
	}
	firstID := first.(api.CreateEventSubscription201JSONResponse).Id
	disable("rss")
	input.BotId = "missing"
	if create() == nil {
		t.Fatal("accepted a missing Bot")
	}
	if current, err := h.installedByName(ctx, "rss"); err != nil || current.Enabled {
		t.Fatalf("failed save changed plugin state: %+v, %v", current, err)
	}
	if err := h.q.CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: "reader", Name: "Reader", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	input.BotId = "reader"
	input.Enabled = false
	result, err := h.CreateEventSubscription(ctx, api.CreateEventSubscriptionRequestObject{Body: input})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.(api.CreateEventSubscription201JSONResponse).BotId; got != "reader" {
		t.Fatalf("subscription bound to %q", got)
	}
	secondID := result.(api.CreateEventSubscription201JSONResponse).Id
	checkPaused := func() {
		t.Helper()
		if current, err := h.installedByName(ctx, "rss"); err != nil || current.Enabled {
			t.Fatalf("saving a disabled subscription resumed RSS: %+v, %v", current, err)
		}
		if _, err := h.q.GetEventSubscriptionState(ctx, firstID); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("expected original subscription to remain paused: %v", err)
		}
	}
	checkPaused()
	edit := api.UpdateEventSubscriptionRequestObject{SubscriptionId: secondID, Body: &api.EventSubscriptionSettings{Name: "Reader updates", Config: input.Config}}
	h.must(h.UpdateEventSubscription(ctx, edit))
	checkPaused()
	edit.Body.Enabled = true
	h.must(h.UpdateEventSubscription(ctx, edit))
	for _, id := range []string{firstID, secondID} {
		if _, err := h.q.GetEventSubscriptionState(ctx, id); err != nil {
			t.Fatalf("subscription %s did not resume: %v", id, err)
		}
	}
	disable("rss")
	edit.Body.Name = "Renamed"
	h.must(h.UpdateEventSubscription(ctx, edit))
	checkPaused()
}

func TestUserArchivesTwoFeedsAndReadsOffline(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()
	compiled, err := h.compileSource(ctx, "rss.ts", map[string]string{"rss.ts": string(plugins.Source("rss"))})
	if err != nil {
		t.Fatal(err)
	}
	h.builtins["rss"] = &compiled
	h.feed.set(1, `<rss><channel><title>One</title><item><guid>a</guid><content>`+strings.Repeat("文", 4096)+`end</content></item></channel></rss>`)
	h.feed.set(2, `<rss><channel><title>Two</title><item><guid>a</guid><description>Intro</description><link>`+h.feed.srv.URL+`/page/3</link></item></channel></rss>`)
	h.feed.set(3, "<article>Full original text<script>hidden</script></article>")
	create := func(page string) (api.CreateEventSubscriptionResponseObject, error) {
		return h.CreateEventSubscription(ctx, api.CreateEventSubscriptionRequestObject{Body: &api.CreateEventSubscriptionInput{Plugin: "rss", ActivateBuiltin: new(true), Enabled: true, BotId: "default", Config: api.PluginConfig{"url": h.feed.srv.URL + "/page/" + page}}})
	}
	for _, page := range []string{"1", "2"} {
		created, err := create(page)
		if err != nil {
			t.Fatal(err)
		}
		s := api.EventSubscription(created.(api.CreateEventSubscription201JSONResponse))
		if s.ArticleCount == nil || *s.ArticleCount != 1 || s.Processing.Mode != "collect" || s.Name == "" {
			t.Fatalf("unexpected subscription %+v", s)
		}
	}
	if _, err := create("1"); err == nil {
		t.Fatal("duplicate accepted")
	}
	h.feed.srv.Close()
	rows, err := h.q.SearchArchive(ctx, sqlc.SearchArchiveParams{Bot: "default"})
	if err != nil || len(rows) != 2 {
		t.Fatalf("search: %+v %v", rows, err)
	}
	for _, row := range rows {
		args := map[string]any{"article": row.ArticleID}
		want := "Full original text"
		if row.Status == "feed" {
			args["offset"] = 4096
			want = "end"
		}
		result, err := h.archiveTool(ctx, "default", "read", args)
		if err != nil || !strings.Contains(result, want) || strings.Contains(result, "hidden") {
			t.Fatalf("offline read %.220s %v", result, err)
		}
		if _, err := h.archiveTool(ctx, "other", "read", args); err == nil {
			t.Fatal("cross-Bot read")
		}
	}
}
