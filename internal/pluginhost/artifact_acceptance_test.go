package pluginhost

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/artifact"
)

func TestUserPublishesPluginArtifactAndReadsItFromSourceHistory(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()
	store := artifact.New(t.TempDir(), nil)
	if err := store.Start(); err != nil {
		t.Fatal(err)
	}
	h.ConfigureArtifacts(store)

	// Given an enabled Source with a publication handler.
	const manifest = `{"apiVersion":2,"name":"archive","version":"1.0.0","sources":{
		"config":{"schema":{"type":"object"},"secrets":[]},"webhook":{"maxBody":1024},
		"artifacts":{"write":true}}}`
	script := `globalThis.dexPlugin = { async webhook(req) {
		const input = JSON.parse(req.body);
		const ref = input.referenceOnly
			? {id: input.id, version: 1}
			: await dex.artifacts.publish({title: "Report", filename: "report.txt",
				contentType: "text/plain", content: input.content, contentBase64: input.base64, artifactId: input.id});
		return {response: {status: 200, body: JSON.stringify(ref)}, events: [
			{...` + item("artifact", "1") + `, changeKey: input.key, artifacts: [{id: ref.id, version: ref.version, title:"Report"}]}
		]};
	} };`
	install := func(name, declaration string) string {
		t.Helper()
		h.install(strings.Replace(declaration, `"archive"`, `"`+name+`"`, 1), script)
		row, err := h.q.GetInstalledPlugin(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		h.must(h.SetPluginModuleEnabled(t.Context(), api.SetPluginModuleEnabledRequestObject{
			Name: name, Module: "sources", Body: &api.PluginModuleEnableInput{Enabled: true, Digest: row.Digest},
		}))
		created, err := h.CreateSource(t.Context(), api.CreateSourceRequestObject{Body: &api.CreateSourceInput{
			Plugin: name, BotId: "default", Name: name, Enabled: true, Config: api.PluginConfig{},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return api.Source(created.(api.CreateSource201JSONResponse)).Id
	}
	id := install("archive", manifest)
	deliver := func(sourceID, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/hooks/sources/"+sourceID, strings.NewReader(body))
		r.SetPathValue("id", sourceID)
		w := httptest.NewRecorder()
		h.ServeWebhook(w, r)
		return w
	}

	// When the webhook publishes a report and includes the version in its Event.
	body := `{"key":"report","content":"original report"}`
	if got := deliver(id, body); got.Code != 200 {
		t.Fatalf("want successful publication through the Source, got %d: %s", got.Code, got.Body)
	}
	if got := deliver(id, body); got.Code != 200 {
		t.Fatalf("want retry to succeed, got %d: %s", got.Code, got.Body)
	}

	// Then history has one Event with one reference and the Artifact store serves the bytes.
	page, err := h.ListSourceEvents(ctx, api.ListSourceEventsRequestObject{SourceId: id})
	if err != nil {
		t.Fatal(err)
	}
	events := page.(api.ListSourceEvents200JSONResponse).Events
	if len(events) != 1 || events[0].Artifacts == nil || len(*events[0].Artifacts) != 1 {
		t.Fatalf("want one Event with one Artifact, got %+v", events)
	}
	ref := (*events[0].Artifacts)[0]
	saved, err := store.Get(ref.Id)
	if err != nil || len(saved.Versions) != 1 {
		t.Fatalf("retry must retain one Version: %+v, %v", saved, err)
	}
	_, f, err := store.Open(ref.Id, int(ref.Version))
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || string(data) != "original report" {
		t.Fatalf("want stored report bytes, got %q, %v", data, err)
	}

	// When the plugin updates the same Artifact, a retry of the same update retains its version.
	for range 2 {
		if got := deliver(id, `{"key":"update","id":"`+ref.Id+`","base64":"cmV2aXNlZCByZXBvcnQ="}`); got.Code != 200 {
			t.Fatalf("want update accepted, got %d: %s", got.Code, got.Body)
		}
	}
	saved, err = store.Get(ref.Id)
	if err != nil || len(saved.Versions) != 2 {
		t.Fatalf("want two Versions after update and retry, got %+v, %v", saved, err)
	}

	// Given another approved Plugin, its Source can neither append nor cite an Artifact from archive.
	foreign := install("foreign", manifest)
	denied := strings.Replace(manifest, `"artifacts":{"write":true}`, `"artifacts":{"write":false}`, 1)
	noWrite := install("no-write", denied)
	for _, call := range []struct{ sourceID, body string }{
		{foreign, `{"key":"foreign-update","id":"` + ref.Id + `","content":"foreign content"}`},
		{foreign, `{"key":"foreign-reference","id":"` + ref.Id + `","referenceOnly":true}`},
		{noWrite, `{"key":"without-grant","content":"unapproved report"}`},
	} {
		if got := deliver(call.sourceID, call.body); got.Code != 500 {
			t.Fatalf("want rejected publication or reference, got %d: %s", got.Code, got.Body)
		}
	}
	// Reinstalling the same name must not transfer ownership of the old Artifact.
	h.must(h.DeletePlugin(ctx, api.DeletePluginRequestObject{Name: "archive"}))
	reinstalled := install("archive", manifest)
	if got := deliver(reinstalled, `{"key":"stale-owner","id":"`+ref.Id+`","content":"new installation"}`); got.Code != 500 {
		t.Fatalf("want the previous installation's Artifact rejected, got %d", got.Code)
	}
	saved, err = store.Get(ref.Id)
	if err != nil || len(saved.Versions) != 2 || h.events() != 2 {
		t.Fatalf("rejected calls changed durable history: %+v, %v, %d Events", saved, err, h.events())
	}
}
