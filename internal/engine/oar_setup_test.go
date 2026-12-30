package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/dexoar"
)

func TestUserDiscoversAndSetsUpOARRuntimes(t *testing.T) {
	t.Parallel()

	// Given a dex-oar helper that exposes installation, account, and setup RPCs.
	dir := t.TempDir()
	waitCancel := filepath.Join(dir, "wait-cancel")
	cancelSeen := filepath.Join(dir, "cancel-seen")
	helper := filepath.Join(dir, "setup-helper.mjs")
	src := `
import fs from "node:fs";
import readline from "node:readline";
const waitCancel = process.env.WAIT_CANCEL;
const cancelSeen = process.env.CANCEL_SEEN;
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
let pendingLogin = null;
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  switch (req.method) {
    case "runtime.installation":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: [
          { runtimeId: "codex", target:"a".repeat(64), installation: { kind: "available", version: "1.0", command: "/bin/codex" } },
          { runtimeId: "opencode", installation: { kind: "not_found" } },
          { runtimeId: "claude", error: "private-error" },
        ],
      });
      break;
    case "runtime.accountStatus":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: [
          { runtimeId: "codex", status: { kind: "logged_out" } },
          { runtimeId: "claude", error: "private-error" },
        ],
      });
      break;
    case "runtime.install":
      if (p.runtimeId === "opencode" && p.line === "v2") {
        send({jsonrpc:"2.0",method:"session.event",params:{handleId:p.handleId,sessionId:p.handleId,event:{kind:"install_progress",stageIndex:0,totalStages:2,phase:"started",detail:"private-data"}}});
        send({ jsonrpc: "2.0", id: req.id, result: { runtimeId: "opencode", result: { kind: "installed" } } });
      } else {
        send({ jsonrpc: "2.0", id: req.id, error: { code: -32000, message: "private-output private-stderr" } });
      }
      break;
    case "runtime.upgrade":
      if(p.target !== "a".repeat(64)) throw Error("invalid target");
      send({jsonrpc:"2.0",id:req.id,result:{runtimeId:p.runtimeId,result:{kind:"current"}}});
      return;
    case "runtime.check":
      send({jsonrpc:"2.0",id:req.id,result:{runtimeId:p.runtimeId,result:{kind:"ok",latest:"2.0",updateAvailable:true}}});
      return;
    case "runtime.login":
      if (p.runtimeId === "claude") {
        send({ jsonrpc: "2.0", id: req.id, result: { runtimeId: "claude", result: { kind: "manual" } } });
        break;
      }
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: p.handleId, event: { kind: "login_event", event: { kind: "info", message: "private-info" } } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: p.handleId, event: { kind: "login_event", event: { kind: "auth_url", url: "javascript:private-url" } } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: p.handleId, event: { kind: "login_event", event: { kind: "auth_url", url: "https://example.test/authorize" } } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: p.handleId, event: { kind: "login_event", event: { kind: "device_code", verificationUri: "https://example.test/device", userCode: "A1-B2" } } } });
      if (fs.existsSync(waitCancel)) {
        pendingLogin = { id: req.id, handleId: p.handleId };
        break;
      }
      send({ jsonrpc: "2.0", id: req.id, result: { runtimeId: "codex", result: { kind: "logged_in", account: { email: "private-email" } } } });
      break;
    case "runtime.login.cancel":
      fs.writeFileSync(cancelSeen, "canceled");
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true } });
      if (pendingLogin && pendingLogin.handleId === p.handleId) {
        const login = pendingLogin;
        pendingLogin = null;
        send({ jsonrpc: "2.0", id: login.id, error: { code: -32000, message: "canceled" } });
      }
      break;
    default:
      send({ jsonrpc: "2.0", id: req.id, error: { code: -32601, message: "unknown method: " + req.method } });
  }
});
`
	if err := os.WriteFile(helper, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	searchDirs := filepath.SplitList(os.Getenv("PATH"))
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"WAIT_CANCEL=" + waitCancel,
		"CANCEL_SEEN=" + cancelSeen,
	}
	catalog := &Catalog{hostEnv: newToolEnv(dir, map[string]string{"PATH": os.Getenv("PATH")}, nil)}
	catalog.SetDexOARConfig(dexoar.Config{ScriptPath: helper, SearchDirs: searchDirs, Env: env})
	defer func() {
		if catalog.dexoarSup != nil {
			_ = catalog.dexoarSup.Close()
		}
	}()

	const runnerID = "local"
	// When the user checks what is available on the selected host.
	runtimes, err := catalog.OARRuntimes(t.Context(), runnerID)
	if err != nil {
		t.Fatal(err)
	}

	// Then a failing runtime does not hide the status of the other runtimes.
	for _, want := range []OARRuntime{
		{ID: "codex", Target: "local/codex/" + strings.Repeat("a", 64), Installation: "available", Version: "1.0", Command: "/bin/codex", Status: "logged_out"},
		{ID: "opencode", Installation: "not_found", Status: "unknown"},
		{ID: "claude", Installation: "unknown", Status: "unknown"},
	} {
		if !slices.ContainsFunc(runtimes, func(row OARRuntime) bool { return reflect.DeepEqual(row, want) }) {
			t.Errorf("runtimes = %+v, missing %+v", runtimes, want)
		}
	}

	// When the user installs an OpenCode release line and signs in to Codex.
	var events []OAREvent
	emit := func(event OAREvent) error {
		events = append(events, event)
		return nil
	}
	if err := catalog.SetupOAR(t.Context(), runnerID, "install", "opencode", "v2", "", emit); err != nil {
		t.Fatal(err)
	}
	if err := catalog.SetupOAR(t.Context(), runnerID, "login", "codex", "", "", emit); err != nil {
		t.Fatal(err)
	}

	// Then the user only sees browser actions the UI can safely present.
	want := []OAREvent{
		{Kind: "progress", Message: "Stage 1 of 2 · started"},
		{Kind: "auth_url", URL: "https://example.test/authorize"},
		{Kind: "device_code", URL: "https://example.test/device", Code: "A1-B2"},
	}
	if !slices.Equal(events, want) {
		t.Errorf("login events = %+v, want %+v", events, want)
	}
	events = nil
	if err := catalog.SetupOAR(t.Context(), runnerID, "check", "codex", "", "", emit); err != nil || !slices.Equal(events, []OAREvent{{Kind: "result", Message: "Update available · 2.0"}}) {
		t.Fatalf("check: %+v, %v", events, err)
	}
	if err := catalog.SetupOAR(t.Context(), runnerID, "uninstall", "codex", "", "", emit); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("missing confirmation: %v", err)
	}
	target := runtimes[0].Target
	for _, bad := range []string{"", "other/codex/" + strings.Repeat("a", 64), "local/pi/" + strings.Repeat("a", 64), "local/codex/bad"} {
		if err := catalog.SetupOAR(t.Context(), runnerID, "upgrade", "codex", "", bad, emit); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("upgrade target %q: %v", bad, err)
		}
	}
	if err := catalog.SetupOAR(t.Context(), runnerID, "upgrade", "codex", "", target, emit); err != nil {
		t.Fatal(err)
	}
	events = nil
	if err := catalog.SetupOAR(t.Context(), runnerID, "login", "claude", "", "", emit); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(events, []OAREvent{{Kind: "manual"}}) {
		t.Errorf("manual login events = %+v, want manual handoff", events)
	}
	if err := catalog.SetupOAR(t.Context(), runnerID, "install", "codex", "", "", emit); err == nil || strings.Contains(err.Error(), "private-") {
		t.Errorf("install error = %v, want a safe failure", err)
	}
	if err := catalog.SetupOAR(t.Context(), runnerID, "install", "--help", "", "", emit); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("invalid runtime error = %v, want ErrInvalidInput", err)
	}

	// When the user cancels after receiving a login URL, then runtime.login.cancel stops the flow.
	if err := os.WriteFile(waitCancel, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err = catalog.SetupOAR(ctx, runnerID, "login", "codex", "", "", func(OAREvent) error {
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("canceled login error = %v, want context.Canceled", err)
	}
	// api.Login dispatches runtime.login.cancel asynchronously via context.AfterFunc.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, statErr := os.Stat(cancelSeen); statErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Errorf("dex-oar did not receive runtime.login.cancel")
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// A Runner without Node.js yields a distinct error the caller can act on.
	emptyPath := t.TempDir()
	noNode := &Catalog{hostEnv: newToolEnv(emptyPath, map[string]string{"PATH": emptyPath}, nil)}
	noNode.SetDexOARConfig(dexoar.Config{SearchDirs: []string{emptyPath}})
	defer func() {
		if noNode.dexoarSup != nil {
			_ = noNode.dexoarSup.Close()
		}
	}()
	if _, err := noNode.OARRuntimes(t.Context(), runnerID); !errors.Is(err, dexoar.ErrNodeNotFound) {
		t.Errorf("error = %v, want dexoar.ErrNodeNotFound", err)
	}
}
