import readline from "node:readline";

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(`${JSON.stringify(obj)}\n`);
let messages = 112000;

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
        result: {
          ok: true,
          nodeVersion: process.version,
          oarVersion: "fixture",
          runtimes: ["claude", "codex"],
        },
      });

      return;
    case "runtime.installation":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: [
          {
            runtimeId: p.runtimeId || "claude",
            installation: { kind: "available" },
            capabilities: p.runtimeId === "codex" ? { manualCompaction: { kind: "supported" } } : {},
          },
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
          capabilities: {
            session: {},
            methods: { compact: p.runtimeId === "codex", contextBreakdown: true, resources: true },
          },
        },
      });

      return;
    case "session.compact":
      messages = 12000;
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "completed" } });

      return;
    case "session.contextBreakdown":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          tokens: 44000 + messages,
          contextWindow: 200000,
          categories: [
            { kind: "used", name: "System prompt", tokens: 12000 },
            {
              kind: "used",
              name: "MCP tools",
              tokens: 24000,
              items: [{ name: "dex__search", tokens: 24000 }],
            },
            { kind: "used", name: "Memory files", tokens: 8000 },
            { kind: "used", name: "Messages", tokens: messages },
          ],
        },
      });

      return;
    case "session.resources":
      send({ jsonrpc: "2.0", id: req.id, result: { rss: 104857600, processes: 3 } });

      return;
    case "session.input":
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted" } });

      send({
        jsonrpc: "2.0",
        method: "session.event",
        params: {
          handleId: p.handleId,
          sessionId: "fixture",
          // The last turn can report an older value than the live breakdown.
          event: { kind: "usage", usage: { context: { tokens: 120000, contextWindow: 200000 } } },
        },
      });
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
