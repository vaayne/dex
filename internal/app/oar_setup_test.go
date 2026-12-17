package app_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
)

func TestUserNeedsOwnerAccessToSetUpOAR(t *testing.T) {
	t.Parallel()
	// Given a workspace protected by an access token and an OAR CLI that waits for consent.
	const token = "test-access-token-for-oar-settings"
	dir := t.TempDir()
	const script = `#!/bin/sh
set -eu
case "$*" in
"installation --json")
  echo '[{"runtimeId":"codex","installation":{"kind":"available","version":"1.0","command":"/bin/codex"}}]';;
"account status --json")
  echo '[{"runtimeId":"codex","status":{"kind":"logged_out"}}]';;
"account login codex --json")
  printf '%s' "$HOME" > "${0%/*}/oar-home"
  echo '{"event":{"kind":"device_code","verificationUri":"https://example.test/device","userCode":"A1-B2"}}'
  while [ ! -f "${0%/*}/oar-consent" ]; do sleep 0.02; done
  echo '{"result":{"runtimeId":"codex","result":{"kind":"logged_in","account":{"email":"private-email"}}}}';;
*) exit 7;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "oar"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	d := startDexHome(t, app.Config{
		DataDir: t.TempDir(), Token: token,
		LoginEnv: func(_ context.Context, base map[string]string) (map[string]string, error) {
			base["PATH"] = dir + string(os.PathListSeparator) + base["PATH"]
			return base, nil
		},
	}, dir)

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
	if len(runtimes.Runtimes) != 1 || runtimes.Runtimes[0].Id != "codex" || runtimes.Runtimes[0].Installation != "available" ||
		runtimes.Runtimes[0].Status == nil || *runtimes.Runtimes[0].Status != "logged_out" {
		t.Fatalf("Owner's local runtimes = %+v", runtimes)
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
	if home, err := os.ReadFile(filepath.Join(dir, "oar-home")); err != nil || string(home) != dir {
		t.Errorf("OAR HOME = %q, want %q (%v)", home, dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "oar-consent"), nil, 0o600); err != nil {
		t.Fatal(err)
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
	// Given an enrolled machine with its own executable search path.
	localBin := t.TempDir()
	if err := os.WriteFile(filepath.Join(localBin, "oar"), []byte("#!/bin/sh\nexit 7\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	d := startDexWith(t, app.Config{
		DataDir: t.TempDir(),
		LoginEnv: func(_ context.Context, base map[string]string) (map[string]string, error) {
			base["PATH"] = localBin
			return base, nil
		},
	})
	m := enrollMachine(t, d)
	m.loginPath = t.TempDir()
	m.connect(d)

	// When OAR is missing on the machine, then the owner sees which executable to install.
	status, body := d.call(t, http.MethodPost, "/api/settings/oar-runtimes", map[string]string{"runnerId": m.envID})
	if status != http.StatusBadGateway || !strings.Contains(body, "executable not found") {
		t.Fatalf("missing OAR on machine: status %d, body %s", status, body)
	}

	// When the machine has OAR, then install runs with the selected release line on that machine.
	const cli = `#!/bin/sh
set -eu
[ "$*" = "install opencode --line v2 --json" ]
printf '%s' "$*" > "${0%/*}/installed"
echo '{"runtimeId":"opencode","install":{"kind":"installed"}}'
`
	if err := os.WriteFile(filepath.Join(m.loginPath, "oar"), []byte(cli), 0o700); err != nil {
		t.Fatal(err)
	}
	status, body = d.call(t, http.MethodPost, "/api/settings/oar-setup", map[string]string{
		"runnerId": m.envID, "action": "install", "runtimeId": "opencode", "line": "v2",
	})
	var event api.OarEvent
	if err := json.Unmarshal([]byte(body), &event); status != http.StatusOK || err != nil || event.Kind != api.OarEventKindDone {
		t.Fatalf("remote install: status %d, body %s, error %v", status, body, err)
	}
	if data, err := os.ReadFile(filepath.Join(m.loginPath, "installed")); err != nil || string(data) != "install opencode --line v2 --json" {
		t.Fatalf("installation marker on machine: %q, %v", data, err)
	}
}
