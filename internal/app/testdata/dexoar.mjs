import fs from "node:fs";
import path from "node:path";
import readline from "node:readline";

const caps = process.env.FIXTURE_CAPS_JSON ? JSON.parse(process.env.FIXTURE_CAPS_JSON) : { mcpTransports: ["stdio"] };
const captureBase = process.env.FIXTURE_CAPTURE_BASE || "";
const skillProof = process.env.FIXTURE_SKILL_PROOF === "1";

const sessions = new Map();
let seq = 0;

function send(obj) {
  process.stdout.write(`${JSON.stringify(obj)}\n`);
}

function writeText(file, content) {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, content);
}

function waitForRelease(fifoPath, captureDir, abortState, onDone) {
  let done = false;
  const finish = () => {
    if (done) return;
    done = true;
    onDone();
  };
  abortState.cancel = () => {
    if (abortState.stream) {
      abortState.stream.destroy();
    }
    finish();
  };
  // fs.createReadStream opens the FIFO on libuv's thread pool so readline stays responsive.
  const stream = fs.createReadStream(fifoPath, { encoding: "utf8" });
  abortState.stream = stream;
  if (!skillProof) {
    stream.on("data", () => {
      stream.destroy();
      finish();
    });
    stream.on("end", finish);
    stream.on("error", finish);
    return;
  }
  const rl = readline.createInterface({ input: stream, crlfDelay: Infinity });
  rl.on("line", (line) => {
    if (abortState.aborted) {
      rl.close();
      stream.destroy();
      finish();
      return;
    }
    if (line === "release") {
      rl.close();
      stream.destroy();
      finish();
      return;
    }
    try {
      const data = fs.readFileSync(line);
      writeText(path.join(captureDir, "cli-skill-proof"), data);
    } catch {
      writeText(path.join(captureDir, "cli-skill-proof"), "missing");
    }
  });
  rl.on("close", finish);
  stream.on("error", finish);
}

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on("line", (line) => {
  const trimmed = line.trim();
  if (!trimmed) return;
  const req = JSON.parse(trimmed);
  const p = req.params ?? {};

  switch (req.method) {
    case "ping":
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true, nodeVersion: process.version, oarVersion: "fixture", runtimes: ["demo"] } });
      return;

    case "runtime.installation":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: [{ runtimeId: p.runtimeId || "demo", installation: { kind: "available" }, capabilities: caps }],
      });
      return;

    case "runtime.models":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: { runtimeId: p.runtimeId || "demo", models: { kind: "ok", models: [{ id: "default" }, { id: "model-a" }] } },
      });
      return;

    case "session.open": {
      const sessionId = p.resume || `session-${process.pid}-${++seq}`;
      const phase = p.resume ? "loaded" : "new";
      if (p.appendSystemPrompt) {
        writeText(path.join(p.cwd, "cli-system"), p.appendSystemPrompt);
      }
      sessions.set(p.handleId, {
        handleId: p.handleId,
        sessionId,
        cwd: p.cwd,
        mcpServers: p.mcpServers ?? null,
        phase,
        abortState: null,
      });
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          handleId: p.handleId,
          sessionId,
          runtimeId: p.runtimeId || "demo",
          capabilities: { session: { images: Boolean(caps.images) }, declared: caps, methods: {} },
        },
      });
      return;
    }

    case "session.input": {
      const active = sessions.get(p.handleId);
      if (!active) {
        send({ jsonrpc: "2.0", id: req.id, error: { code: -32000, message: "session not found" } });
        return;
      }
      const text = String(p.text ?? "");
      const captureDir = captureBase ? path.join(captureBase, text) : active.cwd;
      fs.mkdirSync(captureDir, { recursive: true });
      fs.appendFileSync(path.join(captureDir, "cli-prompts"), text + (process.env.FIXTURE_PROMPT_SEPARATOR ?? "\n"));
      if (fs.existsSync(path.join(captureDir, "cli-capture-mcp"))) {
        writeText(path.join(captureDir, "cli-session-id"), active.sessionId);
        writeText(path.join(captureDir, "cli-mcp"), JSON.stringify(active.mcpServers ?? []));
      }
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted" } });

      const finish = () => {
        active.abortState = null;
        const emit = (event) => send({ jsonrpc: "2.0", method: "session.event", params: { handleId: active.handleId, sessionId: active.sessionId, event } });
        if (text.includes("telegram-message-id-fixture")) {
          emit({ kind: "tool_call_started", callId: "read", tool: "read" });
          emit({ kind: "tool_call_ended", callId: "read", result: "completed" });
          emit({ kind: "text_delta", messageId: "progress", text: "Working" });
          emit({ kind: "text_delta", messageId: "answer", text: "First\n\n" });
          if (!text.includes("only-initial-tool")) {
            emit({ kind: "tool_call_started", callId: "check", tool: "check" });
            emit({ kind: "tool_call_ended", callId: "check", result: "completed" });
          }
          emit({ kind: "text_delta", messageId: "status", text: "Checking" });
          emit({ kind: "text_delta", messageId: "answer", text: "Second" });
        } else if (text.includes("telegram-unphased-fixture")) {
          emit({ kind: "text_delta", text: "Working" });
          emit({ kind: "tool_call_started", callId: "read", tool: "read" });
          emit({ kind: "tool_call_ended", callId: "read", result: "completed" });
          emit({ kind: "text_delta", text: "First\n\n" });
          emit({ kind: "text_delta", text: "Second" });
        } else if (text.includes("telegram-progress-fixture")) {
          emit({ kind: "text_delta", text: "Working", phase: "commentary" });
        } else if (text.includes("telegram-empty-fixture")) {
          emit({ kind: "text_delta", messageId: "start", text: "Starting" });
          emit({ kind: "text_delta", messageId: "empty", phase: "final_answer", text: "" });
        } else if (text.includes("telegram-long-fixture")) {
          emit({ kind: "text_delta", messageId: "intro", text: "First\n\n" });
          emit({ kind: "text_delta", messageId: "body", text: "x".repeat(34000) });
          emit({ kind: "text_delta", messageId: "end", text: "\n\nLast" });
        } else if (text.includes("telegram-final-fixture")) {
          for (let i = 0; i < 8; i++) {
            if (i === 0 || i === 7) emit({ kind: "text_delta", text: i === 0 ? "Progress A" : "Progress B", messageId: String(i), phase: "commentary" });
            emit({ kind: "tool_call_started", callId: String(i), tool: "read" });
            emit({ kind: "tool_call_ended", callId: String(i), result: "completed" });
          }
          emit({ kind: "text_delta", text: "Checking", messageId: "check" });
          emit({ kind: "text_delta", text: "", messageId: "check", phase: "commentary" });
          emit({ kind: "text_delta", text: "Done.\n\n", messageId: "answer" });
          emit({ kind: "text_delta", text: "| Item | State |\n| --- | --- |\n| A | OK |\n\n[Report](https://example.org/)", messageId: "answer" });
          emit({ kind: "text_delta", text: "", messageId: "answer", phase: "final_answer" });
        } else if (!text.includes("silent")) {
          const firstLine = text.split("\n")[0].replaceAll('"', "").replaceAll("\\", "").slice(0, 120);
          send({
            jsonrpc: "2.0",
            method: "session.event",
            params: { handleId: active.handleId, sessionId: active.sessionId, event: { kind: "text_delta", text: `${active.phase}: ${firstLine}` } },
          });
        }
        active.phase = "loaded";
        send({
          jsonrpc: "2.0",
          method: "session.event",
          params: { handleId: active.handleId, sessionId: active.sessionId, event: { kind: "turn_ended", outcome: { kind: "completed" } } },
        });
      };

      const fifoPath = path.join(captureDir, "cli-release");
      let isFifo = false;
      try {
        isFifo = fs.statSync(fifoPath).isFIFO();
      } catch {
        isFifo = false;
      }
      if (isFifo && (skillProof || fs.existsSync(path.join(captureDir, "cli-capture-mcp")))) {
        const abortState = { aborted: false, stream: null, cancel: null };
        active.abortState = abortState;
        waitForRelease(fifoPath, captureDir, abortState, () => {
          if (abortState.aborted) {
            send({
              jsonrpc: "2.0",
              method: "session.event",
              params: { handleId: active.handleId, sessionId: active.sessionId, event: { kind: "turn_ended", outcome: { kind: "aborted", reason: "aborted" } } },
            });
            return;
          }
          finish();
        });
        return;
      }
      finish();
      return;
    }

    case "session.abort": {
      const active = sessions.get(p.handleId);
      if (active?.abortState) {
        active.abortState.aborted = true;
        active.abortState.cancel?.();
      }
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted" } });
      return;
    }

    case "session.close": {
      const active = sessions.get(p.handleId);
      if (active?.abortState) {
        active.abortState.aborted = true;
        active.abortState.cancel?.();
      }
      sessions.delete(p.handleId);
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true } });
      return;
    }

    default:
      send({ jsonrpc: "2.0", id: req.id, error: { code: -32601, message: `unknown method: ${req.method}` } });
  }
});
rl.on("close", () => process.exit(0));
