package app_test

import (
	"archive/zip"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/cookiejar"
	"slices"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/vault"
	"github.com/recally-io/dex/internal/vmbudget"
)

const pluginSettings = "/api/settings/plugins"

func TestUserTracksASignedSourceAndSharesTheModelVMBudget(t *testing.T) {
	// This test exhausts a process-wide budget. Keep it separate from parallel tests.
	const accessToken = "test-plugin-management-access-token"
	const secret = "test-webhook-secret-for-calendar-deliveries"
	dataDir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dataDir, Token: accessToken})
	conn := controlWriteDB(t, dataDir)
	admin := func(method, path string, body, out any, want int) {
		t.Helper()
		pluginRequest(t, d, method, path, accessToken, body, out, want)
	}
	// Given a protected workspace. The Owner must install the built-in and confirm its wildcard.
	d.must(t, http.MethodGet, pluginSettings, nil, nil, http.StatusUnauthorized)
	var list api.PluginList
	admin(http.MethodGet, pluginSettings, nil, &list, http.StatusOK)
	i := slices.IndexFunc(list.Builtins, func(p api.PluginPackageView) bool { return p.Manifest.Name == "webhook" })
	if !list.Available || len(list.Installed) != 0 || i < 0 || len(list.Builtins[i].Permissions.Events["*"].May) != 2 {
		t.Fatalf("built-in is not offered with its wildcard permissions: %+v", list)
	}
	pkg := list.Builtins[i]
	wrong := pkg.Permissions
	wrong.Objects = []string{"event"}
	request := api.InstallPluginJSONBody{Builtin: new("webhook"), Digest: pkg.Digest, Permissions: jsontext.Value(taskJSON(t, wrong))}
	admin(http.MethodPost, pluginSettings, request, nil, http.StatusConflict)
	request.Permissions = jsontext.Value(strings.Replace(taskJSON(t, pkg.Permissions), `{`, `{"unknownPermission":true,`, 1))
	admin(http.MethodPost, pluginSettings, request, nil, http.StatusConflict)
	if n := count(t, conn, "SELECT count(*) FROM plugins"); n != 0 {
		t.Fatalf("permission mismatch installed %d packages", n)
	}
	request.Permissions = jsontext.Value(taskJSON(t, pkg.Permissions))
	var installed api.InstalledPlugin
	admin(http.MethodPost, pluginSettings, request, &installed, http.StatusOK)
	if installed.Enabled {
		t.Fatal("a new install is already enabled")
	}
	admin(http.MethodPut, pluginSettings+"/webhook/enabled", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	sources := pluginSettings + "/webhook/sources"
	var source api.PluginSource
	admin(http.MethodPost, sources, api.PluginSourceSettings{Name: "Calendar", Enabled: true, Config: api.PluginConfig{}, TaskBotId: "default"}, &source, http.StatusCreated)
	if source.Id == "" || source.HookPath != "/hooks/"+source.Id {
		t.Fatalf("Source has no generated hook path: %+v", source)
	}
	path := sources + "/" + source.Id
	admin(http.MethodPut, path+"/secrets/webhookSecret", map[string]string{"value": secret}, nil, http.StatusNoContent)
	admin(http.MethodPut, path+"/secrets/notDeclared", map[string]string{"value": secret}, nil, http.StatusBadRequest)
	var view jsonValue
	admin(http.MethodGet, path, nil, &view, http.StatusOK)
	if strings.Contains(string(view), secret) {
		t.Fatal("Source response included its secret")
	}
	// The public hook accepts the old wire format, including an arbitrary event and object type.
	body := `{ "type":"calendar.meeting.created", "changeKey":"event-1:v1", "objects":[{"type":"custom meeting","key":"meet-1"}], "title":"Réunion", "occurredAt":"2026-11-21T03:00:00Z" }` + "\n"
	signedPluginDelivery(t, d, source.HookPath, secret, "d1", body, http.StatusNoContent)
	signedPluginDelivery(t, d, source.HookPath, secret, "d1", body, http.StatusNoContent)
	signedPluginDelivery(t, d, source.HookPath, secret, "distinct-receipt", body, http.StatusNoContent)
	signedPluginDelivery(t, d, source.HookPath, "wrong-key", "d2", body, http.StatusUnauthorized)
	if n := count(t, conn, "SELECT count(*) FROM events"); n != 1 {
		t.Fatalf("want one committed Event, got %d", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM tasks WHERE title = 'Réunion'"); n != 1 {
		t.Fatalf("want one routed Task, got %d", n)
	}
	admin(http.MethodPut, pluginSettings+"/webhook/enabled", map[string]bool{"enabled": false}, nil, http.StatusNoContent)
	signedPluginDelivery(t, d, source.HookPath, secret, "d2", body, http.StatusNotFound)
	admin(http.MethodPut, pluginSettings+"/webhook/enabled", map[string]bool{"enabled": true}, nil, http.StatusNoContent)

	// An authenticated model caller can use code mode before the shared budget is full.
	var main sessionListItem
	admin(http.MethodGet, "/api/bots/default/sessions/main", nil, &main, http.StatusOK)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	d.srv.Client().Jar = jar
	d.must(t, http.MethodPost, "/api/session", map[string]string{"token": accessToken}, nil, http.StatusNoContent)
	callModel := func(code, want string) {
		t.Helper()
		if answer := taskTool(t, d, main.ID, "codemode", map[string]string{"code": code}); !strings.Contains(answer, want) {
			t.Fatalf("model code mode result: %q, want %q", answer, want)
		}
	}
	callModel(`text("model-vm-ran")`, "model-vm-ran")

	func() {
		for range 4 {
			release, err := vmbudget.AcquireWorker()
			if err != nil {
				t.Fatal(err)
			}
			defer release()
		}
		// The size check precedes VM admission, even under saturation.
		signedPluginDelivery(t, d, source.HookPath, secret, "large", strings.Repeat("x", (1<<20)+1), http.StatusRequestEntityTooLarge)
		signedPluginDelivery(t, d, source.HookPath, secret, "d2", body, http.StatusServiceUnavailable)
		callModel(`text("cannot start")`, vmbudget.ErrFull.Error())
	}()
	if n := count(t, conn, "SELECT count(*) FROM events"); n != 1 {
		t.Fatalf("rejected deliveries wrote Events: %d", n)
	}
	admin(http.MethodDelete, pluginSettings+"/webhook", nil, nil, http.StatusNoContent)
	signedPluginDelivery(t, d, source.HookPath, secret, "d2", body, http.StatusNotFound)
	if n := count(t, conn, "SELECT count(*) FROM plugin_sources"); n != 0 {
		t.Fatalf("deleted plugin left %d Sources", n)
	}
	if value, err := vault.New(dataDir).Credential("plugin-source/" + source.Id); value != "" || err != nil {
		t.Fatalf("deleted plugin left a vault credential: present=%t, err=%v", value != "", err)
	}
	t.Logf("artifact: webhook=%s, digest=%s, one Event and one Task", source.HookPath, pkg.Digest)
}

func TestUserInstallsOnlyValidPackagesAndGetsOnlyConfirmedEventRights(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	conn := controlWriteDB(t, dir)
	const manifest = `{"apiVersion":1,"name":"custom","version":"1","config":{"schema":{},"secrets":[]},"trigger":{"webhook":{"maxBody":4096},"objects":["issue"],"events":{"opened":{"may":[]},"*":{"may":["createTask"]}}}}`
	const script = `(()=>{ globalThis.dexPlugin = {webhook({body}) {
const {type,count,status=204,objectType="issue"} = JSON.parse(body);
if (type === "timeout") { for (;;) {} }
const events = Array.from({length:count}, (_, i) => ({id:type+i,type,objects:[{type:objectType,key:type+i}],occurredAt:"2026-11-21T03:00:00Z"}));
return {response:{status},events};
}}; })();`
	prepare := func(m, js string, extra bool) api.PluginPackageInput {
		return api.PluginPackageInput{Package: new(zipForPluginTest(t, m, js, extra))}
	}
	inspect := func(in api.PluginPackageInput) api.InstallPluginJSONBody {
		var preview api.PluginPackageView
		d.must(t, http.MethodPost, pluginSettings+"/inspect", in, &preview, http.StatusOK)
		return api.InstallPluginJSONBody{Package: in.Package, Permissions: jsontext.Value(taskJSON(t, preview.Permissions)), Digest: preview.Digest}
	}
	// Given packages that cannot be installed.
	for _, noHandler := range []string{`(()=>{ globalThis.dexPlugin = {}; })();`, `return true;`} {
		badHandler := inspect(prepare(manifest, noHandler, false))
		d.must(t, http.MethodPost, pluginSettings, badHandler, nil, http.StatusBadRequest)
	}
	for _, bad := range []api.PluginPackageInput{
		prepare(manifest, script, true),
		prepare(manifest, strings.Repeat(" ", (5<<20)+1), false),
		prepare(strings.Replace(manifest, `"apiVersion":1`, `"apiVersion":1,"permissions":{}`, 1), script, false),
	} {
		d.must(t, http.MethodPost, pluginSettings, api.InstallPluginJSONBody{Package: bad.Package}, nil, http.StatusBadRequest)
	}
	if n := count(t, conn, "SELECT count(*) FROM plugins"); n != 0 {
		t.Fatalf("invalid install changed %d rows", n)
	}
	valid := inspect(prepare(manifest, script, false))
	d.must(t, http.MethodPost, pluginSettings, valid, nil, http.StatusOK)
	nextManifest := strings.ReplaceAll(strings.Replace(manifest, `"version":"1"`, `"version":"2"`, 1), `"*"`, `"other"`)
	update := inspect(prepare(nextManifest, script, false))
	badUpdate := update
	badUpdate.Permissions = jsontext.Value(`{"secrets":[],"objects":["issue"],"events":{}}`)
	d.must(t, http.MethodPost, pluginSettings, badUpdate, nil, http.StatusConflict)
	if n := count(t, conn, "SELECT count(*) FROM plugins WHERE digest = '"+valid.Digest+"'"); n != 1 {
		t.Fatal("failed update changed the installed digest")
	}

	base := pluginSettings + "/custom"
	d.must(t, http.MethodPut, base+"/enabled", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	settings := api.PluginSourceSettings{Name: "Routed", Enabled: true, Config: api.PluginConfig{}, TaskBotId: "default", HoldUnmatched: true}
	var routed, unrouted api.PluginSource
	d.must(t, http.MethodPost, base+"/sources", settings, &routed, http.StatusCreated)
	settings.Name, settings.TaskBotId = "Unrouted", ""
	d.must(t, http.MethodPost, base+"/sources", settings, &unrouted, http.StatusCreated)

	// An exact record-only rule overrides the wildcard. A create right still needs a Bot.
	for _, step := range []struct {
		path, body string
		status     int
	}{
		{routed.HookPath, `{"type":"opened","count":1}`, 204},
		{unrouted.HookPath, `{"type":"other","count":1}`, 204},
		{routed.HookPath, `{"type":"other","count":1,"objectType":"missing"}`, 500},
		{routed.HookPath, `{"type":"other","count":101}`, 500},
		{routed.HookPath, `{"type":"other","count":1,"status":400}`, 500},
	} {
		signedPluginDelivery(t, d, step.path, "", "ignored", step.body, step.status)
	}
	if n := count(t, conn, "SELECT count(*) FROM events"); n != 2 {
		t.Fatalf("want two Events, got %d", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM tasks"); n != 0 {
		t.Fatalf("want no Tasks, got %d", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM event_holds"); n != 1 {
		t.Fatalf("only the event with a declared right may be held, got %d", n)
	}
	d.must(t, http.MethodGet, base+"/sources/"+routed.Id, nil, &routed)
	if routed.LastError == "" {
		t.Fatal("the invalid result is missing from Source diagnostics")
	}
	signedPluginDelivery(t, d, routed.HookPath, "", "time-limit", `{"type":"timeout","count":1}`, 500)
	d.must(t, http.MethodGet, base+"/sources/"+routed.Id, nil, &routed)
	if !strings.Contains(routed.LastError, "timeout") {
		t.Fatalf("expected a timeout in Source diagnostics, got %q", routed.LastError)
	}
	// If the commit barrier fails after routing, the receipt, Event, and Task all roll back.
	execSQL(t, conn, `CREATE TRIGGER fail_delivery_commit BEFORE UPDATE OF last_run ON plugin_sources
	WHEN new.last_error = '' BEGIN SELECT RAISE(ABORT, 'test delivery write failure'); END`)
	signedPluginDelivery(t, d, routed.HookPath, "", "transaction-failure", `{"type":"other","count":1}`, 500)
	if n := count(t, conn, "SELECT count(*) FROM events"); n != 2 {
		t.Fatalf("failed delivery left Events: %d", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM tasks"); n != 0 {
		t.Fatalf("failed delivery left Tasks: %d", n)
	}
	execSQL(t, conn, `DROP TRIGGER fail_delivery_commit`)
	signedPluginDelivery(t, d, routed.HookPath, "", "transaction-retry", `{"type":"other","count":1}`, 204)
	if n := count(t, conn, "SELECT count(*) FROM tasks"); n != 1 {
		t.Fatalf("retry did not route the Event: %d Tasks", n)
	}

	var updated api.InstalledPlugin
	d.must(t, http.MethodPut, base+"/config", map[string]any{"mailbox": "alerts"}, nil, http.StatusNoContent)
	d.must(t, http.MethodPost, pluginSettings, update, &updated, http.StatusOK)
	if !updated.Enabled || updated.Manifest.Version != "2" || updated.Digest != update.Digest || updated.Config["mailbox"] != "alerts" {
		t.Fatalf("update lost installed settings: %+v", updated)
	}
	d.must(t, http.MethodGet, base+"/sources/"+routed.Id, nil, &routed)
	signedPluginDelivery(t, d, routed.HookPath, "", "no-type-rule", `{"type":"unknown","count":1}`, 500)
	settings.Enabled = false
	d.must(t, http.MethodPut, base+"/sources/"+routed.Id, settings, &routed)
	signedPluginDelivery(t, d, routed.HookPath, "", "disabled-source", `{"type":"other","count":1}`, 404)
}

func zipForPluginTest(t *testing.T, manifest, script string, extra bool) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{"plugin.json": manifest, "index.js": script}
	if extra {
		files["readme.md"] = "not permitted"
	}
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

type jsonValue []byte

func (v *jsonValue) UnmarshalJSON(data []byte) error { *v = bytes.Clone(data); return nil }

func pluginRequest(t *testing.T, d *dex, method, path, token string, body, out any, want int) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, d.srv.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := d.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != want {
		t.Fatalf("%s %s: got %d; want %d: %s", method, path, res.StatusCode, want, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatal(err)
		}
	}
}

func signedPluginDelivery(t *testing.T, d *dex, path, secret, delivery, body string, want int) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, d.srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(body))
	if len(body) > 1<<20 {
		req.ContentLength = -1 // Exercise the streaming limit, not the Content-Length check.
	}
	req.Header.Set("X-Dex-Delivery", delivery)
	req.Header.Set("X-Dex-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	client := &http.Client{Transport: d.srv.Client().Transport}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != want {
		data, _ := io.ReadAll(res.Body)
		t.Fatalf("deliver %s: got %d; want %d: %s", delivery, res.StatusCode, want, data)
	}
}
