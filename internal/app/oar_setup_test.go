package app_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
)

func writeFakeNode(t *testing.T, binDir, helperPath string) {
	t.Helper()
	realNode, err := exec.LookPath("node")
	if err != nil {
		t.Skipf("node not available: %v", err)
	}
	quote := func(s string) string {
		return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
	}
	wrapper := fmt.Sprintf("#!/bin/sh\nif [ \"${1:-}\" = \"--version\" ]; then\n  echo v24.14.1\n  exit 0\nfi\nexec %s %s\n", quote(realNode), quote(helperPath))
	if err := os.WriteFile(filepath.Join(binDir, "node"), []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestUserNeedsOwnerAccessToSetUpOAR(t *testing.T) {
	t.Parallel()
	// Given a workspace protected by an access token and a dex-oar helper that waits for consent.
	const token = "test-access-token-for-oar-settings"
	dir := t.TempDir()
	helper := filepath.Join(dir, "setup-helper.mjs")
	src := `
import fs from "node:fs";
import path from "node:path";
import readline from "node:readline";
const base = ` + mustJSONString(dir) + `;
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  switch (req.method) {
    case "runtime.installation":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: [{ runtimeId: "codex", installation: { kind: "available", version: "1.0", command: "/bin/codex" } }],
      });
      break;
    case "runtime.accountStatus":
      send({ jsonrpc: "2.0", id: req.id, result: [{ runtimeId: "codex", status: { kind: "logged_out" } }] });
      break;
    case "runtime.login": {
      fs.writeFileSync(path.join(base, "oar-home"), process.env.HOME ?? "");
      send({
        jsonrpc: "2.0",
        method: "session.event",
        params: {
          handleId: p.handleId,
          sessionId: p.handleId,
          event: { kind: "login_event", event: { kind: "device_code", verificationUri: "https://example.test/device", userCode: "A1-B2" } },
        },
      });
      const consent = path.join(base, "oar-consent");
      const timer = setInterval(() => {
        if (fs.existsSync(consent)) {
          clearInterval(timer);
          send({ jsonrpc: "2.0", id: req.id, result: { runtimeId: "codex", result: { kind: "logged_in", account: { email: "private-email" } } } });
        }
      }, 20);
      break;
    }
    case "runtime.login.cancel":
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true } });
      break;
    default:
      send({ jsonrpc: "2.0", id: req.id, error: { code: -32601, message: "unknown method: " + req.method } });
  }
});
`
	if err := os.WriteFile(helper, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	writeFakeNode(t, dir, helper)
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
	if err := os.WriteFile(filepath.Join(localBin, "node"), []byte("#!/bin/sh\nexit 7\n"), 0o700); err != nil {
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

	// When Node.js is missing on the machine, then the owner sees what to install.
	status, body := d.call(t, http.MethodPost, "/api/settings/oar-runtimes", map[string]string{"runnerId": m.envID})
	if status != http.StatusBadGateway || !strings.Contains(body, "Node.js 24 or newer is required") {
		t.Fatalf("missing Node.js on machine: status %d, body %s", status, body)
	}

	// When the machine has Node.js 24+, then install runs with the selected release line on that machine.
	helper := filepath.Join(m.loginPath, "install-helper.mjs")
	marker := filepath.Join(m.loginPath, "installed")
	src := `
import fs from "node:fs";
import readline from "node:readline";
const marker = ` + mustJSONString(marker) + `;
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  if (req.method === "runtime.install" && p.runtimeId === "opencode" && p.line === "v2") {
    fs.writeFileSync(marker, "install " + p.runtimeId + " " + p.line);
    send({ jsonrpc: "2.0", id: req.id, result: { runtimeId: "opencode", result: { kind: "installed" } } });
    return;
  }
  send({ jsonrpc: "2.0", id: req.id, error: { code: -32601, message: "unexpected: " + req.method } });
});
`
	if err := os.WriteFile(helper, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	writeFakeNode(t, m.loginPath, helper)

	status, body = d.call(t, http.MethodPost, "/api/settings/oar-setup", map[string]string{
		"runnerId": m.envID, "action": "install", "runtimeId": "opencode", "line": "v2",
	})
	var event api.OarEvent
	if err := json.Unmarshal([]byte(body), &event); status != http.StatusOK || err != nil || event.Kind != api.OarEventKindDone {
		t.Fatalf("remote install: status %d, body %s, error %v", status, body, err)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "install opencode v2" {
		t.Fatalf("installation marker on machine: %q, %v", data, err)
	}
}

func mustJSONString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}
