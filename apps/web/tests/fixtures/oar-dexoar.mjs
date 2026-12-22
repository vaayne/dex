import readline from "node:readline";

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(`${JSON.stringify(obj)}\n`);

rl.on("line", (line) => {
  const trimmed = line.trim();

  if (!trimmed) return;

  const req = JSON.parse(trimmed);
  const p = req.params ?? {};

  switch (req.method) {
    case "ping":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: { ok: true, nodeVersion: process.version, oarVersion: "fixture", runtimes: ["claude"] },
      });

      return;
    case "runtime.installation":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: [
          { runtimeId: p.runtimeId || "claude", installation: { kind: "available" }, capabilities: {} },
        ],
      });

      return;
    case "runtime.models":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          runtimeId: p.runtimeId || "claude",
          models: {
            kind: "ok",
            models: [
              { id: "model-a", displayName: "Model A" },
              { id: "model-b", displayName: "Model B" },
            ],
          },
        },
      });

      return;
    case "runtime.accountUsage": {
      const hour = 3600000;

      const window = (label, durationMs, usedRatio, until) => ({
        label,
        durationMs,
        usedRatio,
        resetsAt: new Date(Date.now() + until).toISOString(),
      });

      const windows =
        p.runtimeId === "antigravity"
          ? [
              window("Gemini Models · Five Hour Limit", 5 * hour, 0.04, 4.5 * hour),
              window("Gemini Models · Weekly Limit", 168 * hour, 0.22, 126 * hour),
              window("Claude and GPT models · Five Hour Limit", 5 * hour, 1, 2 * hour),
              window("Claude and GPT models · Weekly Limit", 168 * hour, 0.8, 48 * hour),
            ]
          : p.runtimeId === "codex"
            ? [window("Weekly", 168 * hour, 0.21, -hour)]
            : [];

      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          runtimeId: p.runtimeId,
          accountUsage: {
            kind: windows.length ? "available" : "unsupported",
            plan: p.runtimeId === "antigravity" ? "Google AI Ultra" : "Pro",
            rateLimited: p.runtimeId === "codex",
            windows,
          },
        },
      });

      return;
    }

    case "session.open":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          handleId: p.handleId,
          sessionId: "fixture",
          runtimeId: p.runtimeId || "claude",
          capabilities: { session: {}, methods: {} },
        },
      });

      return;
    case "session.input":
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted" } });
      send({
        jsonrpc: "2.0",
        method: "session.event",
        params: {
          handleId: p.handleId,
          sessionId: "fixture",
          event: { kind: "text_delta", text: "OAR reply" },
        },
      });
      send({
        jsonrpc: "2.0",
        method: "session.event",
        params: {
          handleId: p.handleId,
          sessionId: "fixture",
          event: { kind: "turn_ended", outcome: { kind: "completed" } },
        },
      });

      return;
    case "session.abort":
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted" } });

      return;
    case "session.close":
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true } });

      return;
    default:
      send({ jsonrpc: "2.0", id: req.id, error: { code: -32601, message: `unknown method: ${req.method}` } });
  }
});

rl.on("close", () => process.exit(0));
