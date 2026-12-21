package app_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/testutil/fakeagy"
	"github.com/vaayne/dex/internal/testutil/fakecodex"
)

func TestUserNeedsOwnerAccessToSetUpOAR(t *testing.T) {
	t.Parallel()
	// Given a workspace protected by an access token.
	const token = "test-access-token-for-oar-settings"
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), Token: token})

	// When callers try to discover or set up CLI runtimes.
	const list = "/api/settings/oar-runtimes"
	const setup = "/api/settings/oar-setup"
	for _, path := range []string{list, setup} {
		// Then only the owner can reach the Settings endpoint.
		if res := d.request(t, http.MethodPost, path, `{}`, nil); res.StatusCode != http.StatusUnauthorized {
			t.Errorf("POST %s without owner access: got %d, want 401", path, res.StatusCode)
		}
	}
	owner := map[string]string{"Authorization": "Bearer " + token}
	if res := d.request(t, http.MethodPost, setup, `{"runnerId":"local","action":"uninstall","runtimeId":"codex"}`, owner); res.StatusCode != http.StatusBadRequest {
		t.Errorf("Unsupported setup action: got %d, want 400", res.StatusCode)
	}
	post := func(path, body string) *http.Response {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		t.Cleanup(cancel)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", owner["Authorization"])
		res, err := d.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusOK {
			defer res.Body.Close()
			raw, _ := io.ReadAll(res.Body)
			t.Fatalf("POST %s = status %d, body %s", path, res.StatusCode, raw)
		}
		if !strings.Contains(res.Header.Get("Cache-Control"), "no-store") {
			t.Errorf("POST %s allowed cached responses", path)
		}
		return res
	}
	res := post(list, `{"runnerId":"local"}`)
	defer res.Body.Close()
	var runtimes api.ListOarRuntimes200JSONResponse
	if err := json.UnmarshalRead(res.Body, &runtimes); err != nil {
		t.Fatal(err)
	}
	codex := -1
	for i, runtime := range runtimes.Runtimes {
		if runtime.Id == "codex" {
			codex = i
		}
	}
	if codex < 0 || runtimes.Runtimes[codex].Installation != "available" ||
		runtimes.Runtimes[codex].Status == nil || *runtimes.Runtimes[codex].Status != "logged_in" {
		t.Fatalf("Owner's local runtimes = %+v", runtimes.Runtimes)
	}

	// Then the owner sees the device code before login finishes, and only the result kind after consent.
	res = post(setup, `{"runnerId":"local","action":"login","runtimeId":"codex"}`)
	defer res.Body.Close()
	if got := res.Header.Get("Content-Type"); got != "application/x-ndjson" {
		t.Fatalf("setup Content-Type = %q", got)
	}
	dec := jsontext.NewDecoder(res.Body)
	var event api.OarEvent
	if err := json.UnmarshalDecode(dec, &event); err != nil {
		t.Fatal(err)
	}
	if event.Kind != api.OarEventKindDeviceCode || event.Code == nil || *event.Code != "A1-B2" || event.Url == nil || *event.Url != "https://example.test/device" {
		t.Fatalf("setup event = %+v", event)
	}
	if err := json.UnmarshalDecode(dec, &event); err != nil || event.Kind != api.OarEventKindDone {
		t.Fatalf("setup completion = %+v, %v", event, err)
	}
	if extra, err := dec.ReadValue(); !errors.Is(err, io.EOF) {
		t.Fatalf("setup produced data after completion: %s (%v)", extra, err)
	}
}

func TestUserInstallsOARRuntimeOnTheSelectedMachine(t *testing.T) {
	t.Parallel()
	// Given an enrolled machine with Codex on its executable search path.
	d := startDexWith(t, app.Config{DataDir: t.TempDir()})
	m := enrollMachine(t, d)
	m.loginPath = t.TempDir()
	if _, err := fakecodex.WriteWrapper(m.loginPath, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	m.connect(d)

	status, body := d.call(t, http.MethodPost, "/api/settings/oar-runtimes", map[string]string{"runnerId": m.envID})
	var runtimes api.ListOarRuntimes200JSONResponse
	codex := -1
	if status == http.StatusOK && json.Unmarshal([]byte(body), &runtimes) == nil {
		for i, runtime := range runtimes.Runtimes {
			if runtime.Id == "codex" {
				codex = i
			}
		}
	}
	if codex < 0 || runtimes.Runtimes[codex].Installation != "available" ||
		runtimes.Runtimes[codex].Command == nil || *runtimes.Runtimes[codex].Command != filepath.Join(m.loginPath, "codex") {
		t.Fatalf("Codex on machine: status %d, body %s", status, body)
	}

	// Installing when Codex is available is a no-op and the setup stream completes.
	status, body = d.call(t, http.MethodPost, "/api/settings/oar-setup", map[string]string{
		"runnerId": m.envID, "action": "install", "runtimeId": "codex",
	})
	var event api.OarEvent
	if err := json.Unmarshal([]byte(body), &event); status != http.StatusOK || err != nil || event.Kind != api.OarEventKindDone {
		t.Fatalf("remote install: status %d, body %s, error %v", status, body, err)
	}
}

func TestUserSetsUpAntigravityOnTheSelectedMachine(t *testing.T) {
	t.Parallel()
	d := startDexWith(t, app.Config{DataDir: t.TempDir()})
	m := enrollMachine(t, d)
	m.loginPath = t.TempDir()
	if _, err := fakeagy.WriteWrapper(m.loginPath, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	m.connect(d)

	status, body := d.call(t, http.MethodPost, "/api/settings/oar-runtimes", map[string]string{"runnerId": m.envID})
	var runtimes api.ListOarRuntimes200JSONResponse
	if status != http.StatusOK || json.Unmarshal([]byte(body), &runtimes) != nil {
		t.Fatalf("runtimes: status %d, body %s", status, body)
	}
	index := -1
	for i, runtime := range runtimes.Runtimes {
		if runtime.Id == "antigravity" {
			index = i
		}
	}
	if index < 0 || runtimes.Runtimes[index].Installation != "available" ||
		runtimes.Runtimes[index].Command == nil || *runtimes.Runtimes[index].Command != filepath.Join(m.loginPath, "agy") ||
		runtimes.Runtimes[index].Version == nil || *runtimes.Runtimes[index].Version != "1.6.0" ||
		runtimes.Runtimes[index].Status == nil || *runtimes.Runtimes[index].Status != "logged_in" {
		t.Fatalf("Antigravity on machine = %+v", runtimes.Runtimes)
	}

	status, body = d.call(t, http.MethodPost, "/api/settings/oar-setup", map[string]string{
		"runnerId": m.envID, "action": "install", "runtimeId": "antigravity",
	})
	var event api.OarEvent
	if err := json.Unmarshal([]byte(strings.TrimSpace(body)), &event); status != http.StatusOK || err != nil || event.Kind != api.OarEventKindDone {
		t.Fatalf("remote install: status %d, body %s, error %v", status, body, err)
	}

	status, body = d.call(t, http.MethodPost, "/api/settings/oar-setup", map[string]string{
		"runnerId": m.envID, "action": "login", "runtimeId": "antigravity",
	})
	if status != http.StatusOK {
		t.Fatalf("remote login: status %d, body %s", status, body)
	}
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if len(lines) != 2 {
		t.Fatalf("remote login events = %q", body)
	}
	var urlEvent, manualEvent api.OarEvent
	if err := json.Unmarshal([]byte(lines[0]), &urlEvent); err != nil || urlEvent.Kind != api.OarEventKindAuthUrl ||
		urlEvent.Url == nil || !strings.HasPrefix(*urlEvent.Url, "https://accounts.google.com/") {
		t.Fatalf("remote login url = %s (%v)", lines[0], err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &manualEvent); err != nil || manualEvent.Kind != api.OarEventKindManual {
		t.Fatalf("remote login manual = %s (%v)", lines[1], err)
	}
}
