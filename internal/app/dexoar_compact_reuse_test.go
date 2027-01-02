package app_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner/outbound"
)

const compactSynthScript = `
import fs from "node:fs";
import readline from "node:readline";
const statsFile = process.env.STATS_FILE;
const ctrlFile = process.env.CTRL_FILE;
const mcpBridge = process.env.MCP_BRIDGE === "1";
const activeTurn = process.env.ACTIVE_TURN || "reject";
const stats = { opens: [], compacts: [], closes: [], closeHandles: [], inputs: [], lockErrors: 0, externalRejections: 0, mcpAcks: 0, inputsAtCompactEnd: -1 };
const save = () => fs.writeFileSync(statsFile, JSON.stringify(stats));
save();
const readCtrl = () => {
  try { return JSON.parse(fs.readFileSync(ctrlFile, "utf8")); } catch { return {}; }
};
const timers = new Set();
const afterRelease = (gate, fn) => {
  const timer = setInterval(() => {
    if (fs.existsSync(gate + ".release")) {
      clearInterval(timer);
      timers.delete(timer);
      fn();
    }
  }, 10);
  timers.add(timer);
};

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
let nextThread = 0;
const handles = new Map();
const openThreads = new Map();
const opening = new Map();

const lockErrorData = (style) => {
  if (style === "structured") return { name: "SessionUnavailableError", reason: "in_use" };
  if (style === "legacy") return { name: "SessionUnavailableError" };
  if (style === "archived") return { name: "SessionUnavailableError", reason: "archived" };
  return { name: "SessionUnavailableError", reason: "in_use" };
};
const lockErrorMessage = (style, sid) => {
  if (style === "legacy") return "codex thread/resume failed: thread " + sid + " is already controlled on this connection";
  if (style === "archived") return "codex thread/resume failed: thread " + sid + " is archived";
  return "codex thread/resume failed: thread " + sid + " already has an active writer";
};

async function ackMCP(servers) {
  if (!mcpBridge || !Array.isArray(servers) || servers.length === 0) return;
  const srv = servers[0] || {};
  const env = srv.env || {};
  if (!env.DEX_MCP_URL || !env.DEX_MCP_TOKEN) return;
  const headers = {
    "Authorization": "Bearer " + env.DEX_MCP_TOKEN,
    "Content-Type": "application/json",
    "Accept": "application/json, text/event-stream",
  };
  const post = (body, extra) => fetch(env.DEX_MCP_URL, { method: "POST", headers: { ...headers, ...(extra || {}) }, body: JSON.stringify(body) }).then((r) => r.text());
  try {
    await post({ jsonrpc: "2.0", id: 1, method: "initialize", params: { protocolVersion: "2025-11-25", capabilities: {}, clientInfo: { name: "synth", version: "1" } } });
    await post({ jsonrpc: "2.0", id: 2, method: "tools/list", params: {} });
    await post({}, { "X-Dex-MCP-Bridge-Ack": "tools/list" });
    stats.mcpAcks++;
    save();
  } catch {}
}

async function handleLine(line) {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  const ctrl = readCtrl();
  switch (req.method) {
    case "runtime.installation":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: [{
          runtimeId: p.runtimeId,
          installation: { kind: "available", version: "0.114.0" },
          capabilities: {
            mcpTransports: mcpBridge ? ["stdio"] : undefined,
            manualCompaction: { kind: "supported", activeTurn },
          },
        }],
      });
      break;
    case "runtime.models":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          runtimeId: p.runtimeId,
          models: { kind: "ok", models: [{ id: "codex-synth", displayName: "Codex Synth", default: true }] },
        },
      });
      break;
    case "session.open": {
      stats.opens.push({ handleId: p.handleId, resume: p.resume || "", cwd: p.cwd || "" });
      save();
      const finishOpen = async () => {
        const sid = p.resume || ("synth-thread-" + (++nextThread));
        if (entry.canceled) {
          // Late rt.session completion was disposed by the daemon before close resolved.
          stats.closes.push({ handleId: p.handleId, sessionId: sid });
          stats.closeHandles.push(p.handleId);
          save();
          send({ jsonrpc: "2.0", id: req.id, error: { code: -32000, message: "session open canceled" } });
          return;
        }
        await ackMCP(p.mcpServers);
        if (p.resume && openThreads.has(p.resume)) {
          stats.lockErrors++;
          save();
          send({
            jsonrpc: "2.0",
            id: req.id,
            error: { code: -32000, message: lockErrorMessage("structured", p.resume), data: lockErrorData("structured") },
          });
          return;
        }
        handles.set(p.handleId, sid);
        openThreads.set(sid, p.handleId);
        save();
        send({
          jsonrpc: "2.0",
          id: req.id,
          result: {
            handleId: p.handleId,
            sessionId: sid,
            runtimeId: p.runtimeId,
            capabilities: { session: { queue: { durable: false } }, methods: { compact: true } },
          },
        });
      };
      if (ctrl.externalLock && p.resume) {
        stats.externalRejections++;
        save();
        send({
          jsonrpc: "2.0",
          id: req.id,
          error: { code: -32000, message: lockErrorMessage(ctrl.externalLock, p.resume), data: lockErrorData(ctrl.externalLock) },
        });
        break;
      }
      let resolveDone;
      const entry = { canceled: false, done: new Promise((r) => { resolveDone = r; }) };
      opening.set(p.handleId, entry);
      try {
        if (ctrl.openGate && (!ctrl.openGateResume || p.resume === ctrl.openGateResume)) {
          fs.writeFileSync(ctrl.openGate + ".started", String(p.handleId));
          await new Promise((resolve) => {
            const t = setInterval(() => {
              if (fs.existsSync(ctrl.openGate + ".release")) {
                clearInterval(t);
                resolve();
              }
            }, 10);
          });
        }
        await finishOpen();
      } finally {
        opening.delete(p.handleId);
        resolveDone();
      }
      break;
    }
    case "session.input": {
      const sid = handles.get(p.handleId);
      stats.inputs.push({ handleId: p.handleId, sessionId: sid || "", text: p.text });
      save();
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted" } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: sid, event: { kind: "text_delta", text: "reply:" + sid + ":" + stats.inputs.length } } });
      const finishTurn = () => {
        send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: sid, event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
      };
      if (ctrl.inputGate) {
        fs.writeFileSync(ctrl.inputGate + ".started", String(sid));
        afterRelease(ctrl.inputGate, finishTurn);
      } else {
        finishTurn();
      }
      break;
    }
    case "session.compact": {
      const sid = handles.get(p.handleId) || "";
      stats.compacts.push({ handleId: p.handleId, sessionId: sid });
      save();
      const respondCompact = () => {
        stats.inputsAtCompactEnd = stats.inputs.length;
        save();
        if (ctrl.compactError) {
          send({
            jsonrpc: "2.0",
            id: req.id,
            error: {
              code: -32000,
              message: String(ctrl.compactError).replaceAll("{SID}", sid),
              data: ctrl.compactErrorData || { name: "RuntimeError" },
            },
          });
          return;
        }
        if (ctrl.compactOutcome) {
          const raw = JSON.stringify(ctrl.compactOutcome).replaceAll("{SID}", sid);
          send({ jsonrpc: "2.0", id: req.id, result: JSON.parse(raw) });
          return;
        }
        send({ jsonrpc: "2.0", id: req.id, result: { kind: "completed" } });
      };
      if (ctrl.compactGate) {
        fs.writeFileSync(ctrl.compactGate + ".started", sid);
        afterRelease(ctrl.compactGate, respondCompact);
      } else {
        respondCompact();
      }
      break;
    }
    case "session.close": {
      const openingEntry = opening.get(p.handleId);
      if (openingEntry) {
        openingEntry.canceled = true;
        if (ctrl.openGate) {
          fs.writeFileSync(ctrl.openGate + ".closing", String(p.handleId));
        }
        await openingEntry.done;
        const lateSid = handles.get(p.handleId);
        if (lateSid !== undefined && !ctrl.keepLockOnClose) {
          handles.delete(p.handleId);
          if (openThreads.get(lateSid) === p.handleId) openThreads.delete(lateSid);
          stats.closes.push({ handleId: p.handleId, sessionId: lateSid });
          stats.closeHandles.push(p.handleId);
          save();
        }
        send({ jsonrpc: "2.0", id: req.id, result: { ok: true, handleId: p.handleId } });
        break;
      }
      const sid = handles.get(p.handleId);
      const respondClose = () => {
        handles.delete(p.handleId);
        if (sid && openThreads.get(sid) === p.handleId && !ctrl.keepLockOnClose) {
          openThreads.delete(sid);
        }
        stats.closes.push({ handleId: p.handleId, sessionId: sid || "" });
        stats.closeHandles.push(p.handleId);
        save();
        if (ctrl.closeError) {
          send({ jsonrpc: "2.0", id: req.id, error: { code: -32000, message: String(ctrl.closeError).replaceAll("{SID}", sid || "") } });
          return;
        }
        send({ jsonrpc: "2.0", id: req.id, result: { ok: true } });
      };
      if (ctrl.closeGate) {
        fs.writeFileSync(ctrl.closeGate + ".started", String(sid || ""));
        afterRelease(ctrl.closeGate, respondClose);
      } else {
        respondClose();
      }
      break;
    }
  }
}

rl.on("line", (line) => { void handleLine(line); });
rl.on("close", () => { for (const t of timers) clearInterval(t); process.exit(0); });
`

type compactFixture struct {
	d         *dex
	m         *machine
	provider  string
	statsFile string
	ctrlFile  string
}

type compactStats struct {
	Opens []struct {
		HandleID string `json:"handleId"`
		Resume   string `json:"resume"`
		Cwd      string `json:"cwd"`
	} `json:"opens"`
	Compacts []struct {
		HandleID  string `json:"handleId"`
		SessionID string `json:"sessionId"`
	} `json:"compacts"`
	Closes []struct {
		HandleID  string `json:"handleId"`
		SessionID string `json:"sessionId"`
	} `json:"closes"`
	CloseHandles []string `json:"closeHandles"`
	Inputs       []struct {
		HandleID  string `json:"handleId"`
		SessionID string `json:"sessionId"`
		Text      string `json:"text"`
	} `json:"inputs"`
	LockErrors         int `json:"lockErrors"`
	ExternalRejections int `json:"externalRejections"`
	MCPAcks            int `json:"mcpAcks"`
	InputsAtCompactEnd int `json:"inputsAtCompactEnd"`
}

func startCompactFixture(t *testing.T, mcpBridge bool) *compactFixture {
	t.Helper()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	m := enrollMachine(t, d)
	script := filepath.Join(m.state, "dexoar-codex.mjs")
	if err := os.WriteFile(script, []byte(compactSynthScript), 0o600); err != nil {
		t.Fatal(err)
	}
	statsFile := filepath.Join(t.TempDir(), "stats.json")
	ctrlFile := filepath.Join(t.TempDir(), "ctrl.json")
	mcpFlag := "0"
	if mcpBridge {
		mcpFlag = "1"
	}
	binDir := writeDexOARNode(t, script, map[string]string{
		"STATS_FILE": statsFile, "CTRL_FILE": ctrlFile, "MCP_BRIDGE": mcpFlag, "ACTIVE_TURN": "reject",
	})
	m.loginPath = binDir + string(os.PathListSeparator) + os.Getenv("PATH")
	m.connectWithInfo(d, outbound.Ready{CLIHostKey: "test-machine", CLIMCPCommand: "dex-agent", CLIMCPURL: d.srv.URL + engine.CLIMCPPath})

	const providerID = "codex-remote-synth"
	var saved api.Provider
	d.must(t, http.MethodPut, "/api/settings/providers/"+providerID, map[string]string{
		"api": "oar", "args": "codex", "runnerId": m.envID,
	}, &saved)
	if saved.Error != nil {
		t.Fatalf("save provider error: %s", *saved.Error)
	}
	return &compactFixture{d: d, m: m, provider: providerID, statsFile: statsFile, ctrlFile: ctrlFile}
}

func (f *compactFixture) writeCtrl(t *testing.T, ctrl map[string]any) {
	t.Helper()
	data, err := json.Marshal(ctrl)
	if err != nil {
		t.Fatal(err)
	}
	tmp := f.ctrlFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, f.ctrlFile); err != nil {
		t.Fatal(err)
	}
}

func (f *compactFixture) stats(t *testing.T) compactStats {
	t.Helper()
	var s compactStats
	raw, err := os.ReadFile(f.statsFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func (f *compactFixture) configureSession(t *testing.T, sessionPath string) {
	t.Helper()
	f.d.must(t, http.MethodPut, sessionPath+"/runner", map[string]string{"runnerId": f.m.envID}, nil)
	f.d.must(t, http.MethodPut, sessionPath+"/settings", map[string]string{"provider": f.provider, "modelId": "codex-synth"}, nil)
}

func (f *compactFixture) convertedMain(t *testing.T) (string, *watcher) {
	t.Helper()
	var source apiBot
	f.d.must(t, http.MethodPost, "/api/bots", map[string]string{
		"name": "ConvertedCodex", "provider": f.provider, "modelId": "codex-synth",
	}, &source, http.StatusCreated)
	var main sessionListItem
	f.d.must(t, http.MethodGet, "/api/bots/"+source.ID+"/sessions/main", nil, &main)
	convertSource(t, f.d, source.ID)
	sessionPath := fmt.Sprintf("/api/bots/coordinator/sessions/%d", main.ID)
	f.configureSession(t, sessionPath)
	return sessionPath, f.d.watchPath(t, sessionPath+"/events")
}

func (f *compactFixture) botMain(t *testing.T) (string, *watcher) {
	t.Helper()
	var bot apiBot
	f.d.must(t, http.MethodPost, "/api/bots", map[string]string{
		"name": "PlainCodexBot", "provider": f.provider, "modelId": "codex-synth",
	}, &bot, http.StatusCreated)
	var main sessionListItem
	f.d.must(t, http.MethodGet, "/api/bots/"+bot.ID+"/sessions/main", nil, &main)
	sessionPath := fmt.Sprintf("/api/bots/%s/sessions/%d", bot.ID, main.ID)
	f.configureSession(t, sessionPath)
	return sessionPath, f.d.watchPath(t, sessionPath+"/events")
}

func (f *compactFixture) plainSession(t *testing.T) (string, int64, *watcher) {
	t.Helper()
	var s sessionInfo
	f.d.must(t, http.MethodPost, "/api/bots/default/sessions", nil, &s, http.StatusCreated)
	sessionPath := fmt.Sprintf("/api/bots/default/sessions/%d", s.ID)
	f.configureSession(t, sessionPath)
	return sessionPath, s.ID, f.d.watchPath(t, sessionPath+"/events")
}

func (f *compactFixture) sendOn(t *testing.T, sessionPath string, w *watcher, text, reply string) {
	t.Helper()
	id := uuid.NewV7().String()
	f.d.must(t, http.MethodPost, sessionPath+"/messages", map[string]string{"id": id, "text": text}, nil, http.StatusAccepted)
	w.until(t, "reply "+reply, answeredWith(reply))
}

func assertCompactionBoundary(t *testing.T, w *watcher) {
	t.Helper()
	w.until(t, "compaction boundary", func(tr *transcript) bool {
		for _, it := range tr.items {
			if it.Kind == "boundary" && it.Boundary == "compaction" {
				return true
			}
		}
		return false
	})
}

type asyncHTTPResult struct {
	code int
	body string
	err  error
}

func postJSONAsync(parent context.Context, client *http.Client, url string, body string) <-chan asyncHTTPResult {
	ch := make(chan asyncHTTPResult, 1)
	go func() {
		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
		if err != nil {
			ch <- asyncHTTPResult{err: err}
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			ch <- asyncHTTPResult{err: err}
			return
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		ch <- asyncHTTPResult{code: resp.StatusCode, body: string(raw)}
	}()
	return ch
}

func (f *compactFixture) closeWarm(t *testing.T, sessionPath string, wantCloses int) {
	t.Helper()
	f.d.must(t, http.MethodPost, sessionPath+"/abort", map[string]any{}, nil, http.StatusOK)
	eventually(t, "warm handle closed", func() (bool, any) {
		st := f.stats(t)
		return len(st.Closes) == wantCloses, st
	})
}

func TestUserConvertedProjectMainRemoteCodexCompact(t *testing.T) {
	t.Parallel()
	f := startCompactFixture(t, false)
	sessionPath, w := f.convertedMain(t)
	f.sendOn(t, sessionPath, w, "hello before compact", "reply:synth-thread-1:1")

	f.d.must(t, http.MethodPost, sessionPath+"/compact", map[string]string{
		"id": uuid.NewV7().String(), "instructions": "keep summary",
	}, nil, http.StatusAccepted)
	st := f.stats(t)
	if len(st.Opens) != 1 || len(st.Compacts) != 1 || st.LockErrors != 0 {
		t.Fatalf("expected warm handle reuse with 1 open, 1 compact, 0 lock errors; got %+v", st)
	}
	assertCompactionBoundary(t, w)

	f.sendOn(t, sessionPath, w, "hello after compact", "reply:synth-thread-1:2")
	st = f.stats(t)
	if len(st.Opens) != 1 || len(st.Inputs) != 2 || st.Inputs[1].SessionID != "synth-thread-1" || st.LockErrors != 0 {
		t.Fatalf("expected follow-up turn to reuse synth-thread-1 without reopening; got %+v", st)
	}
}

func TestUserConvertedProjectMainRemoteCodexCompactWithMCPBridge(t *testing.T) {
	t.Parallel()
	f := startCompactFixture(t, true)
	sessionPath, w := f.convertedMain(t)
	f.sendOn(t, sessionPath, w, "hello before compact", "reply:synth-thread-1:1")
	if st := f.stats(t); st.MCPAcks == 0 {
		t.Fatalf("expected healthy MCP bridge handshake, got %+v", st)
	}

	f.d.must(t, http.MethodPost, sessionPath+"/compact", map[string]string{
		"id": uuid.NewV7().String(), "instructions": "keep summary",
	}, nil, http.StatusAccepted)
	assertCompactionBoundary(t, w)
	f.sendOn(t, sessionPath, w, "hello after compact", "reply:synth-thread-1:2")

	st := f.stats(t)
	if len(st.Opens) != 1 || len(st.Compacts) != 1 || st.LockErrors != 0 || st.Inputs[1].SessionID != "synth-thread-1" {
		t.Fatalf("MCP bridge warm compact lost handle or token reuse: %+v", st)
	}
}

func TestUserPlainBotRemoteCodexCompactWarmReuse(t *testing.T) {
	t.Parallel()
	f := startCompactFixture(t, false)
	sessionPath, w := f.botMain(t)
	f.sendOn(t, sessionPath, w, "bot before compact", "reply:synth-thread-1:1")
	f.d.must(t, http.MethodPost, sessionPath+"/compact", map[string]string{
		"id": uuid.NewV7().String(), "instructions": "keep summary",
	}, nil, http.StatusAccepted)
	assertCompactionBoundary(t, w)
	f.sendOn(t, sessionPath, w, "bot after compact", "reply:synth-thread-1:2")
	if st := f.stats(t); len(st.Opens) != 1 || len(st.Compacts) != 1 || st.LockErrors != 0 {
		t.Fatalf("plain bot warm compact: %+v", st)
	}
}

func TestUserRemoteCodexColdCompactExternalLockRecovery(t *testing.T) {
	t.Parallel()
	f := startCompactFixture(t, false)
	sessionPath, id, w := f.plainSession(t)
	f.sendOn(t, sessionPath, w, "establish thread", "reply:synth-thread-1:1")
	before := readCLIBinding(t, f.d, id)
	if !before.ExternalID.Valid || before.ExternalID.String != "synth-thread-1" {
		t.Fatalf("unexpected binding before compact: %+v", before)
	}

	// Close the warm handle so manual compact takes the cold resume path.
	f.closeWarm(t, sessionPath, 1)

	for _, style := range []string{"structured", "legacy"} {
		f.writeCtrl(t, map[string]any{"externalLock": style})
		code, body := f.d.call(t, http.MethodPost, sessionPath+"/compact", map[string]string{"id": uuid.NewV7().String()})
		if code != http.StatusConflict {
			t.Fatalf("external lock (%s) compact status=%d, want 409 body=%s", style, code, body)
		}
		if strings.Contains(body, "synth-thread-1") {
			t.Fatalf("compact error leaked thread ID (%s): %s", style, body)
		}
		after := readCLIBinding(t, f.d, id)
		if after.ExternalID.String != "synth-thread-1" {
			t.Fatalf("external lock rotated thread binding: %+v", after)
		}
	}

	// External writer releases the thread: manual compact and follow-up resume recover.
	f.writeCtrl(t, map[string]any{})
	f.d.must(t, http.MethodPost, sessionPath+"/compact", map[string]string{"id": uuid.NewV7().String()}, nil, http.StatusAccepted)
	f.sendOn(t, sessionPath, w, "resume after external lock", "reply:synth-thread-1:2")
	st := f.stats(t)
	if st.LockErrors != 0 {
		t.Fatalf("unexpected lock errors: %+v", st)
	}
	after := readCLIBinding(t, f.d, id)
	if after.ExternalID.String != "synth-thread-1" {
		t.Fatalf("recovered compact changed thread ID: %q", after.ExternalID.String)
	}
}

func TestUserRemoteCodexTurnExternalLockPreservesThread(t *testing.T) {
	t.Parallel()
	for _, style := range []string{"structured", "legacy"} {
		t.Run(style, func(t *testing.T) {
			t.Parallel()
			f := startCompactFixture(t, false)
			sessionPath, id, w := f.plainSession(t)
			f.sendOn(t, sessionPath, w, "first", "reply:synth-thread-1:1")
			f.d.must(t, http.MethodPost, sessionPath+"/abort", map[string]any{}, nil, http.StatusOK)
			eventually(t, "warm handle closed", func() (bool, any) {
				return len(f.stats(t).Closes) == 1, f.stats(t)
			})

			f.writeCtrl(t, map[string]any{"externalLock": style})
			busyReq := uuid.NewV7().String()
			f.d.must(t, http.MethodPost, sessionPath+"/messages", map[string]string{"id": busyReq, "text": "while externally locked"}, nil, http.StatusAccepted)
			var failure string
			eventually(t, "busy attempt settled", func() (bool, any) {
				r, err := sqlc.New(sessionDB(t, f.d)).GetCliAttempt(t.Context(), busyReq)
				if err != nil {
					return false, err
				}
				if r.Failure.Valid {
					failure = r.Failure.String
					return true, failure
				}
				return false, r
			})
			if !strings.Contains(failure, "The CLI thread is currently busy") || strings.Contains(failure, "synth-thread-1") {
				t.Fatalf("unexpected busy failure text: %q", failure)
			}
			binding := readCLIBinding(t, f.d, id)
			if binding.ExternalID.String != "synth-thread-1" || binding.SeenInput <= 0 {
				t.Fatalf("busy resume clobbered binding anchor: %+v", binding)
			}

			// Release external lock: the next message resumes the original thread without replaying turn 2.
			f.writeCtrl(t, map[string]any{})
			f.sendOn(t, sessionPath, w, "after lock released", "reply:synth-thread-1:2")
			st := f.stats(t)
			if len(st.Inputs) != 2 || st.LockErrors != 0 {
				t.Fatalf("busy input was replayed or thread rotated: %+v", st)
			}
			if st.Inputs[1].SessionID != "synth-thread-1" {
				t.Fatalf("follow-up resumed wrong thread: %+v", st.Inputs[1])
			}
			if !strings.Contains(st.Inputs[1].Text, "while externally locked") || !strings.Contains(st.Inputs[1].Text, "after lock released") {
				t.Fatalf("resumed prompt must carry both the unanswered input and follow-up in one dispatch: %q", st.Inputs[1].Text)
			}
		})
	}
}

func TestUserRemoteCodexManualCompactDuringActiveTurnBusy(t *testing.T) {
	t.Parallel()
	f := startCompactFixture(t, false)
	sessionPath, _, w := f.plainSession(t)
	f.sendOn(t, sessionPath, w, "warm up", "reply:synth-thread-1:1")

	gate := filepath.Join(t.TempDir(), "input-gate")
	f.writeCtrl(t, map[string]any{"inputGate": gate})
	f.d.must(t, http.MethodPost, sessionPath+"/messages", map[string]string{"id": uuid.NewV7().String(), "text": "blocking turn"}, nil, http.StatusAccepted)
	eventually(t, "active turn input started", func() (bool, any) {
		_, err := os.Stat(gate + ".started")
		return err == nil, err
	})
	code, body := f.d.call(t, http.MethodPost, sessionPath+"/compact", map[string]string{"id": uuid.NewV7().String()})
	if code != http.StatusConflict {
		t.Fatalf("compact during active turn status=%d, want 409 body=%s", code, body)
	}
	if strings.Contains(body, "synth-thread-1") {
		t.Fatalf("busy compact leaked thread ID: %s", body)
	}
	if err := os.WriteFile(gate+".release", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	w.until(t, "blocked turn finished", answeredWith("reply:synth-thread-1:2"))
	if st := f.stats(t); st.LockErrors != 0 {
		t.Fatalf("lock errors during active turn rejection: %+v", st)
	}
}

func TestUserConvertedProjectMainRemoteCodexHotCompactMCPAndTurnOverlap(t *testing.T) {
	t.Parallel()
	f := startCompactFixture(t, true)
	sessionPath, w := f.convertedMain(t)
	f.sendOn(t, sessionPath, w, "warm MCP turn", "reply:synth-thread-1:1")

	gate := filepath.Join(t.TempDir(), "hot-compact-gate")
	f.writeCtrl(t, map[string]any{"compactGate": gate})
	compactCh := postJSONAsync(t.Context(), f.d.srv.Client(), f.d.srv.URL+sessionPath+"/compact", `{"id":"`+uuid.NewV7().String()+`"}`)
	eventually(t, "hot compact gate started", func() (bool, any) {
		_, err := os.Stat(gate + ".started")
		return err == nil, err
	})

	// Concurrent turn calls GrantCLIMCP (dexOARBridgeToken) while hot compact runs.
	// Send the message asynchronously because session admission can wait for compact.
	msgID := uuid.NewV7().String()
	msgBody, _ := json.Marshal(map[string]string{"id": msgID, "text": "turn during hot compact"})
	msgCh := postJSONAsync(t.Context(), f.d.srv.Client(), f.d.srv.URL+sessionPath+"/messages", string(msgBody))
	// Confirm the follow-up request is persisted as a submission before releasing compact.
	pendingDB := sessionDB(t, f.d)
	eventually(t, "follow-up submission persisted", func() (bool, any) {
		var status string
		err := pendingDB.QueryRowContext(t.Context(), "SELECT status FROM submissions WHERE id = ?", msgID).Scan(&status)
		return err == nil, err
	})
	if err := os.WriteFile(gate+".release", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if mres := <-msgCh; mres.code != http.StatusAccepted {
		t.Fatalf("message during hot compact status = %d, want 202 (%s)", mres.code, mres.err)
	}
	cr := <-compactCh
	if cr.code != http.StatusAccepted {
		t.Fatalf("hot compact status=%d body=%s", cr.code, cr.body)
	}
	w.until(t, "turn after hot compact", answeredWith("reply:synth-thread-1:2"))
	st := f.stats(t)
	if st.InputsAtCompactEnd != 1 {
		t.Fatalf("turn input was sent before hot compact finished: inputsAtCompactEnd=%d stats=%+v", st.InputsAtCompactEnd, st)
	}
	if len(st.Opens) != 1 || len(st.Compacts) != 1 || len(st.Inputs) != 2 || st.LockErrors != 0 || st.Inputs[1].SessionID != "synth-thread-1" {
		t.Fatalf("expected same token and handle reuse with opens=1 compacts=1 lockErrors=0: %+v", st)
	}
}

func TestUserRemoteCodexColdCompactCancelCleansLateWriter(t *testing.T) {
	t.Parallel()
	f := startCompactFixture(t, false)
	sessionPath, id, w := f.plainSession(t)
	f.sendOn(t, sessionPath, w, "establish thread", "reply:synth-thread-1:1")
	f.closeWarm(t, sessionPath, 1)

	gate := filepath.Join(t.TempDir(), "remote-open-gate")
	f.writeCtrl(t, map[string]any{"openGate": gate, "openGateResume": "synth-thread-1"})

	reqCtx, cancelHTTP := context.WithCancel(context.Background())
	defer cancelHTTP()
	httpCh := postJSONAsync(reqCtx, f.d.srv.Client(), f.d.srv.URL+sessionPath+"/compact", `{"id":"`+uuid.NewV7().String()+`"}`)
	eventually(t, "remote session.open gate started", func() (bool, any) {
		_, err := os.Stat(gate + ".started")
		return err == nil, err
	})

	// Cancel HTTP compact and wait until the remote sidecar observes session.close
	// while session.open is still blocked on the gate before releasing it.
	cancelHTTP()
	eventually(t, "remote session.close reached opening handle", func() (bool, any) {
		_, err := os.Stat(gate + ".closing")
		return err == nil, err
	})
	if err := os.WriteFile(gate+".release", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-httpCh:
		if res.err == nil && res.code == http.StatusAccepted {
			t.Fatalf("canceled HTTP compact unexpectedly returned 202")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("canceled HTTP compact did not settle")
	}

	eventually(t, "late remote writer closed", func() (bool, any) {
		st := f.stats(t)
		closedIDs := map[string]bool{}
		for _, h := range st.CloseHandles {
			closedIDs[h] = true
		}
		for _, o := range st.Opens {
			if o.Resume == "synth-thread-1" && closedIDs[o.HandleID] {
				return true, st
			}
		}
		return false, st
	})

	// Clear the gate and immediately compact and chat on the original thread.
	f.writeCtrl(t, map[string]any{})
	f.d.must(t, http.MethodPost, sessionPath+"/compact", map[string]string{"id": uuid.NewV7().String()}, nil, http.StatusAccepted)
	f.sendOn(t, sessionPath, w, "chat after remote cancel", "reply:synth-thread-1:2")
	st := f.stats(t)
	if st.LockErrors != 0 {
		t.Fatalf("lockErrors after remote late-writer cleanup = %d: %+v", st.LockErrors, st)
	}
	binding := readCLIBinding(t, f.d, id)
	if binding.ExternalID.String != "synth-thread-1" {
		t.Fatalf("thread binding changed after cancel cleanup: %q", binding.ExternalID.String)
	}
}
