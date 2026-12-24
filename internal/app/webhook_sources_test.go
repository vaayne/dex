package app_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"

	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/cookiejar"
	"slices"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/vmbudget"
)

const pluginSettings = "/api/settings/plugins"

func TestUserTracksASignedEventSubscriptionAndHasAnIndependentVMBudget(t *testing.T) {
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
	// Given a protected workspace. The Owner must install the built-in and configure its credentials.
	d.must(t, http.MethodGet, pluginSettings, nil, nil, http.StatusUnauthorized)
	var list api.PluginList
	admin(http.MethodGet, pluginSettings, nil, &list, http.StatusOK)
	i := slices.IndexFunc(list.Builtins, func(p api.PluginPackageView) bool { return p.Manifest.Name == "webhook" })
	if !list.Available || len(list.Installed) != 0 || i < 0 || list.Builtins[i].Manifest.Events == nil || !slices.Equal(list.Builtins[i].Manifest.Events.Config.Secrets, []string{"webhookSecret"}) {
		t.Fatalf("built-in is not offered with its credential names: %+v", list)
	}
	admin(http.MethodPost, pluginSettings, api.PluginPackageInput{Builtin: new("webhook")}, nil, http.StatusOK)
	admin(http.MethodPut, pluginSettings+"/webhook/enabled", api.PluginEnableInput{Enabled: true}, nil, http.StatusOK)
	subscriptions := "/api/settings/events"
	var subscription api.EventSubscription
	admin(http.MethodPost, subscriptions, api.CreateEventSubscriptionInput{Name: "Calendar", Enabled: true, Config: api.PluginConfig{}, Plugin: "webhook", BotId: "default"}, &subscription, http.StatusCreated)
	if subscription.Id == "" || subscription.SessionId == 0 || subscription.HookPath == nil || *subscription.HookPath != "/hooks/events/"+subscription.Id {
		t.Fatalf("Subscription has no generated hook path: %+v", subscription)
	}
	path := subscriptions + "/" + subscription.Id
	admin(http.MethodPut, path+"/secrets/webhookSecret", map[string]string{"value": secret}, nil, http.StatusNoContent)
	admin(http.MethodPut, path+"/secrets/notDeclared", map[string]string{"value": secret}, nil, http.StatusBadRequest)
	var view jsonValue
	admin(http.MethodGet, path, nil, &view, http.StatusOK)
	if strings.Contains(string(view), secret) {
		t.Fatal("Subscription response included its secret")
	}
	// The public hook accepts an arbitrary event and object type.
	body := `{ "type":"calendar.meeting.created", "changeKey":"event-1:v1", "objects":[{"type":"custom meeting","key":"meet-1"}], "title":"Réunion", "occurredAt":"2026-11-21T03:00:00Z" }` + "\n"
	signedPluginDelivery(t, d, *subscription.HookPath, secret, "d1", body, http.StatusNoContent)
	signedPluginDelivery(t, d, *subscription.HookPath, secret, "d1", body, http.StatusNoContent)
	signedPluginDelivery(t, d, *subscription.HookPath, secret, "distinct-receipt", body, http.StatusNoContent)
	signedPluginDelivery(t, d, *subscription.HookPath, "wrong-key", "d2", body, http.StatusUnauthorized)
	var listed api.EventSubscriptionList
	admin(http.MethodGet, subscriptions, nil, &listed, http.StatusOK)
	if len(listed.Events) != 1 || listed.Events[0].Id != subscription.Id {
		t.Fatalf("want the subscription in the events list, got %+v", listed.Events)
	}
	var deliveries api.EventDeliveryPage
	admin(http.MethodGet, path+"/deliveries", nil, &deliveries, http.StatusOK)
	if len(deliveries.Events) != 1 || deliveries.Events[0].Namespace != "source:"+subscription.Id {
		t.Fatalf("want one deduplicated delivery in the existing namespace, got %+v", deliveries.Events)
	}
	if n := count(t, conn, "SELECT count(*) FROM events"); n != 1 {
		t.Fatalf("want one committed Event, got %d", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM tasks WHERE title = 'Réunion'"); n != 0 {
		t.Fatalf("want no automatic Tasks, got %d", n)
	}
	admin(http.MethodPut, pluginSettings+"/webhook/enabled", api.PluginEnableInput{Enabled: false}, nil, http.StatusOK)
	signedPluginDelivery(t, d, *subscription.HookPath, secret, "d2", body, http.StatusNotFound)
	admin(http.MethodPut, pluginSettings+"/webhook/enabled", api.PluginEnableInput{Enabled: true}, nil, http.StatusOK)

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
		signedPluginDelivery(t, d, *subscription.HookPath, secret, "still-available", body, http.StatusNoContent)
		for range 4 {
			release, err := vmbudget.PluginOptions(dataDir).AcquireWorker()
			if err != nil {
				t.Fatal(err)
			}
			defer release()
		}
		// The size check precedes VM admission, even under saturation.
		signedPluginDelivery(t, d, *subscription.HookPath, secret, "large", strings.Repeat("x", (1<<20)+1), http.StatusRequestEntityTooLarge)
		signedPluginDelivery(t, d, *subscription.HookPath, secret, "d2", body, http.StatusServiceUnavailable)
		callModel(`text("cannot start")`, vmbudget.ErrFull.Error())
	}()
	if n := count(t, conn, "SELECT count(*) FROM events"); n != 1 {
		t.Fatalf("rejected deliveries wrote Events: %d", n)
	}
	admin(http.MethodDelete, pluginSettings+"/webhook", nil, nil, http.StatusNoContent)
	signedPluginDelivery(t, d, *subscription.HookPath, secret, "d2", body, http.StatusNotFound)
	if n := count(t, conn, "SELECT count(*) FROM event_subscriptions"); n != 0 {
		t.Fatalf("deleted plugin left %d event subscriptions", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM vault_entries WHERE kind = 'credential' AND name = 'plugin-source/"+subscription.Id+"'"); n != 0 {
		t.Fatalf("deleted plugin left %d vault credentials", n)
	}
	t.Logf("artifact: webhook=%s, one Event and no Tasks", *subscription.HookPath)
}

func TestUserInstallsOnlyValidPackagesAndUpdatesAnActiveSubscription(t *testing.T) {
	// The timeout case holds a process-wide plugin slot.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	conn := controlWriteDB(t, dir)
	const manifest = `{"apiVersion":2,"name":"custom","version":"1","events":{"config":{"schema":{"type":"object"},"secrets":[]},"webhook":{"maxBody":4096}}}`
	const script = `(()=>{ globalThis.dexPlugin = {webhook({body}) {
const {type,count,status=204,objectType="issue"} = JSON.parse(body);
if (type === "timeout") { for (;;) {} }
const events = Array.from({length:count}, (_, i) => ({changeKey:type+i,type,objects:[{type:objectType,key:type+i}],occurredAt:"2026-11-21T03:00:00Z"}));
return {response:{status},receiptKey:type,events};
}}; })();`
	prepare := func(m, js string, extra bool) api.PluginPackageInput {
		files := pluginSourceFixture(m, js)
		if extra {
			files["../bad.js"] = "not permitted"
		}
		return api.PluginPackageInput{Entry: new("index.js"), Files: &files}
	}
	// Given packages that cannot be installed.
	for _, noHandler := range []string{`(()=>{ globalThis.dexPlugin = {}; })();`, `return true;`} {
		d.must(t, http.MethodPost, pluginSettings, prepare(manifest, noHandler, false), nil, http.StatusBadRequest)
	}
	for _, bad := range []api.PluginPackageInput{
		prepare(manifest, script, true),
		prepare(strings.Replace(manifest, `"events":`, `"sources":`, 1), script, false),
		prepare(manifest, strings.Repeat(" ", (5<<20)+1), false),
		prepare(strings.Replace(manifest, `"apiVersion":2`, `"apiVersion":2,"permissions":{}`, 1), script, false),
	} {
		d.must(t, http.MethodPost, pluginSettings, bad, nil, http.StatusBadRequest)
	}
	var list api.PluginList
	d.must(t, http.MethodGet, pluginSettings, nil, &list)
	if len(list.Installed) != 0 {
		t.Fatalf("invalid packages were installed: %+v", list.Installed)
	}
	d.must(t, http.MethodPost, pluginSettings, prepare(manifest, script, false), nil, http.StatusOK)
	d.must(t, http.MethodPut, pluginSettings+"/custom/enabled", api.PluginEnableInput{Enabled: true}, nil)
	var routed api.EventSubscription
	d.must(t, http.MethodPost, "/api/settings/events", api.CreateEventSubscriptionInput{Plugin: "custom", BotId: "default", Name: "Calendar", Enabled: true, Config: api.PluginConfig{}}, &routed, http.StatusCreated)
	path := "/api/settings/events/" + routed.Id
	hook := *routed.HookPath
	signedPluginDelivery(t, d, hook, "", "opened", `{"type":"opened","count":2}`, 204)
	signedPluginDelivery(t, d, hook, "", "oversize", `{"type":"other","count":101}`, 500)
	d.must(t, http.MethodGet, path, nil, &routed)
	if routed.LastError == nil || *routed.LastError == "" {
		t.Fatal("the invalid result is missing from subscription diagnostics")
	}
	signedPluginDelivery(t, d, hook, "", "time-limit", `{"type":"timeout","count":1}`, 500)
	d.must(t, http.MethodGet, path, nil, &routed)
	if routed.LastError == nil || !strings.Contains(*routed.LastError, "timeout") {
		t.Fatalf("expected a timeout in subscription diagnostics, got %v", routed.LastError)
	}
	// If the commit barrier fails after intake, the receipt and Event all roll back.
	execSQL(t, conn, `CREATE TRIGGER fail_delivery_commit BEFORE UPDATE OF last_run ON event_subscriptions
	WHEN new.last_error = '' BEGIN SELECT RAISE(ABORT, 'test delivery write failure'); END`)
	signedPluginDelivery(t, d, hook, "", "transaction-failure", `{"type":"other","count":1}`, 500)
	if n := count(t, conn, "SELECT count(*) FROM events"); n != 2 {
		t.Fatalf("failed delivery left Events: %d", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM tasks"); n != 0 {
		t.Fatalf("failed delivery left Tasks: %d", n)
	}
	execSQL(t, conn, `DROP TRIGGER fail_delivery_commit`)
	signedPluginDelivery(t, d, hook, "", "transaction-retry", `{"type":"other","count":1}`, 204)
	if n := count(t, conn, "SELECT count(*) FROM events"); n != 3 {
		t.Fatalf("retry left %d events", n)
	}
	nextManifest := strings.Replace(manifest, `"version":"1"`, `"version":"2"`, 1)
	update := prepare(nextManifest, script, false)
	var updated api.InstalledPlugin
	d.must(t, http.MethodPost, pluginSettings, update, &updated, http.StatusOK)
	if updated.Manifest.Version != "2" || !updated.Enabled {
		t.Fatalf("update failed: %+v", updated)
	}
	d.must(t, http.MethodPut, path, api.EventSubscriptionSettings{Name: routed.Name, Config: routed.Config, Enabled: false}, &routed)
	signedPluginDelivery(t, d, hook, "", "disabled-subscription", `{"type":"other","count":1}`, 404)
}

func pluginSourceFixture(manifest, script string) map[string]string {
	return map[string]string{"index.js": "const handlers = (() => { let handlers; " +
		strings.ReplaceAll(script, "globalThis.dexPlugin = ", "handlers = ") +
		"\nreturn handlers; })();\nexport default definePlugin({..." + manifest + ", handlers});"}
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
