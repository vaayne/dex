import readline from "node:readline";
import crypto from "node:crypto";
import {
  antigravityRuntime,
  claudeRuntime,
  codebuddyRuntime,
  codexRuntime,
  createRuntimeRegistry,
  devinRuntime,
  dshRuntime,
  factoryRuntime,
  grokRuntime,
  installedSessionCapabilities,
  kimiRuntime,
  museRuntime,
  opencodeRuntime,
  qoderRuntime,
  qwenRuntime,
  type AvailableInstallation,
  type Runtime,
  type Session,
  type SessionOptions,
} from "@botiverse/oar";

const runtimesRegistry = createRuntimeRegistry([
  antigravityRuntime,
  claudeRuntime,
  codebuddyRuntime,
  codexRuntime,
  devinRuntime,
  dshRuntime,
  factoryRuntime,
  grokRuntime,
  kimiRuntime,
  museRuntime,
  opencodeRuntime,
  qwenRuntime,
  qoderRuntime,
]);

type JsonRpcId = string | number | null;

interface JsonRpcRequest {
  jsonrpc?: string;
  id?: JsonRpcId;
  method?: string;
  params?: Record<string, unknown>;
}

interface ActiveSession {
  handleId: string;
  runtimeId: string;
  session: Session;
  unsubscribe: () => void;
}

const OAR_VERSION = "0.156.0";
const sessions = new Map<string, ActiveSession>();
let shuttingDown = false;

function send(msg: Record<string, unknown>): void {
  process.stdout.write(`${JSON.stringify(msg)}\n`);
}

function sendResult(id: JsonRpcId, result: unknown): void {
  send({ jsonrpc: "2.0", id, result });
}

function sendError(id: JsonRpcId, code: number, message: string, data?: unknown): void {
  const err: Record<string, unknown> = { code, message };
  if (data !== undefined) err.data = data;
  send({ jsonrpc: "2.0", id, error: err });
}

function notify(method: string, params: Record<string, unknown>): void {
  send({ jsonrpc: "2.0", method, params });
}

function log(msg: string): void {
  process.stderr.write(`[oar-daemon] ${msg}\n`);
}

function safeJson(value: unknown): unknown {
  return JSON.parse(
    JSON.stringify(value, (_key, v) => (typeof v === "bigint" ? v.toString() : v)),
  );
}

function getRuntime(runtimeId: string): Runtime {
  const rt = runtimesRegistry.get(runtimeId);
  if (!rt) {
    throw new Error(`unknown runtime: ${runtimeId}`);
  }
  return rt;
}

function targetRuntimes(runtimeId: unknown): readonly Runtime[] {
  if (typeof runtimeId === "string" && runtimeId.length > 0) {
    return [getRuntime(runtimeId)];
  }
  return runtimesRegistry.list();
}

async function probeAvailable(rt: Runtime, timeoutMs = 15000): Promise<AvailableInstallation> {
  if (!rt.installation) {
    throw new Error(`runtime ${rt.id} has no installation probe`);
  }
  const snap = await rt.installation({ timeoutMs });
  if (snap.kind !== "available") {
    throw new Error(`runtime ${rt.id} is not available: ${snap.kind}`);
  }
  return snap;
}

function getSession(handleId: unknown): ActiveSession {
  if (typeof handleId !== "string" || !handleId) {
    throw new Error("handleId is required");
  }
  const active = sessions.get(handleId);
  if (!active) {
    throw new Error(`session not found: ${handleId}`);
  }
  return active;
}

function serializeCapabilities(rt: Runtime, inst: AvailableInstallation, session: Session) {
  const decl = installedSessionCapabilities(rt, inst);
  return {
    session: session.capabilities,
    declared: decl,
    methods: {
      steer: typeof session.steer === "function",
      withdraw: typeof session.withdraw === "function",
      compact: typeof session.compact === "function",
      configure: typeof session.configure === "function",
      stopTask: typeof session.stopTask === "function",
    },
  };
}

async function handleMethod(method: string, params: Record<string, unknown>): Promise<unknown> {
  switch (method) {
    case "ping":
      return {
        ok: true,
        nodeVersion: process.version,
        bunVersion: process.versions.bun ?? null,
        oarVersion: OAR_VERSION,
        runtimes: runtimesRegistry.list().map((r) => r.id),
      };

    case "runtime.installation": {
      const timeoutMs = typeof params.timeoutMs === "number" ? params.timeoutMs : 15000;
      const runtimes = targetRuntimes(params.runtimeId);
      const rows = await Promise.all(
        runtimes.map(async (rt) => {
          try {
            const installation = rt.installation ? await rt.installation({ timeoutMs }) : null;
            const capabilities =
              installation && installation.kind === "available"
                ? installedSessionCapabilities(rt, installation)
                : null;
            return { runtimeId: rt.id, installation, capabilities };
          } catch (err) {
            return { runtimeId: rt.id, error: err instanceof Error ? err.message : String(err) };
          }
        }),
      );
      return safeJson(rows);
    }

    case "runtime.accountStatus": {
      const timeoutMs = typeof params.timeoutMs === "number" ? params.timeoutMs : 10000;
      const runtimes = targetRuntimes(params.runtimeId);
      const rows = await Promise.all(
        runtimes.map(async (rt) => {
          try {
            if (!rt.authStatus) {
              return { runtimeId: rt.id, status: { kind: "unsupported" } };
            }
            const inst = await probeAvailable(rt, timeoutMs);
            const status = await rt.authStatus(inst, { timeoutMs });
            return { runtimeId: rt.id, status };
          } catch (err) {
            return { runtimeId: rt.id, error: err instanceof Error ? err.message : String(err) };
          }
        }),
      );
      return safeJson(rows);
    }

    case "runtime.accountUsage": {
      const runtimeId = String(params.runtimeId ?? "");
      const timeoutMs = typeof params.timeoutMs === "number" ? params.timeoutMs : 15000;
      const rt = getRuntime(runtimeId);
      if (!rt.accountUsage) {
        return { runtimeId: rt.id, accountUsage: { kind: "unsupported" } };
      }
      const inst = await probeAvailable(rt, timeoutMs);
      const accountUsage = await rt.accountUsage(inst, { timeoutMs });
      return safeJson({ runtimeId: rt.id, accountUsage });
    }

    case "runtime.models": {
      const runtimeId = String(params.runtimeId ?? "");
      const cwd = String(params.cwd ?? process.cwd());
      const timeoutMs = typeof params.timeoutMs === "number" ? params.timeoutMs : 30000;
      const rt = getRuntime(runtimeId);
      if (!rt.listModels) {
        return { runtimeId: rt.id, models: { kind: "unsupported" } };
      }
      const inst = await probeAvailable(rt, timeoutMs);
      const models = await rt.listModels(inst, { cwd, timeoutMs });
      return safeJson({ runtimeId: rt.id, models });
    }

    case "session.open": {
      const runtimeId = String(params.runtimeId ?? "");
      const cwd = String(params.cwd ?? "");
      if (!cwd) throw new Error("cwd is required");
      const rt = getRuntime(runtimeId);
      const inst = await probeAvailable(rt);
      const opts: SessionOptions = {
        cwd,
        ...(typeof params.model === "string" && params.model ? { model: params.model } : {}),
        ...(typeof params.effort === "string" && params.effort ? { effort: params.effort } : {}),
        ...(typeof params.resume === "string" && params.resume ? { resume: params.resume } : {}),
        ...(typeof params.appendSystemPrompt === "string" && params.appendSystemPrompt
          ? { appendSystemPrompt: params.appendSystemPrompt }
          : {}),
      };
      const session = await rt.session(inst, opts);
      const handleId = crypto.randomUUID();
      const unsubscribe = session.events((event) => {
        notify("session.event", { handleId, sessionId: session.id, event: safeJson(event) });
      });
      sessions.set(handleId, { handleId, runtimeId: rt.id, session, unsubscribe });
      return safeJson({
        handleId,
        sessionId: session.id,
        runtimeId: rt.id,
        capabilities: serializeCapabilities(rt, inst, session),
        placement: session.placement,
      });
    }

    case "session.input": {
      const active = getSession(params.handleId);
      const text = String(params.text ?? "");
      const mode = typeof params.mode === "string" ? params.mode : "input";
      const inputId = typeof params.inputId === "string" ? params.inputId : undefined;
      const opts = inputId ? { inputId } : undefined;
      if (mode === "steer") {
        if (!active.session.steer) {
          throw new Error(`runtime ${active.runtimeId} session does not support steer`);
        }
        return safeJson(await active.session.steer(text, opts));
      }
      if (mode === "queue") {
        return safeJson(await active.session.queue(text, opts));
      }
      return safeJson(await active.session.prompt(text, opts));
    }

    case "session.compact": {
      const active = getSession(params.handleId);
      if (!active.session.compact) {
        throw new Error(`runtime ${active.runtimeId} session does not support compact`);
      }
      const timeoutMs = typeof params.timeoutMs === "number" ? params.timeoutMs : 60000;
      const outcome = await active.session.compact({ timeoutMs });
      return safeJson(outcome);
    }

    case "session.abort": {
      const active = getSession(params.handleId);
      return safeJson(await active.session.abort());
    }

    case "session.close": {
      const active = getSession(params.handleId);
      sessions.delete(active.handleId);
      active.unsubscribe();
      await active.session.dispose();
      return { ok: true, handleId: active.handleId };
    }

    default:
      throw new Error(`method not found: ${method}`);
  }
}

async function shutdown(reason: string): Promise<void> {
  if (shuttingDown) return;
  shuttingDown = true;
  log(`shutting down (${reason}), closing ${sessions.size} active session(s)`);
  const all = [...sessions.values()];
  sessions.clear();
  await Promise.allSettled(
    all.map(async (active) => {
      active.unsubscribe();
      await active.session.dispose();
    }),
  );
  process.exit(0);
}

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });

rl.on("line", (line) => {
  const trimmed = line.trim();
  if (!trimmed) return;
  let req: JsonRpcRequest;
  try {
    req = JSON.parse(trimmed) as JsonRpcRequest;
  } catch (err) {
    sendError(null, -32700, "parse error", err instanceof Error ? err.message : String(err));
    return;
  }
  const id = req.id ?? null;
  if (typeof req.method !== "string" || !req.method) {
    sendError(id, -32600, "invalid request");
    return;
  }
  void handleMethod(req.method, req.params ?? {}).then(
    (result) => {
      if (req.id !== undefined) sendResult(id, result);
    },
    (err) => {
      const message = err instanceof Error ? err.message : String(err);
      const data = err && typeof err === "object" && "code" in err ? { code: (err as { code: unknown }).code } : undefined;
      if (req.id !== undefined) sendError(id, -32000, message, data);
    },
  );
});

rl.on("close", () => {
  void shutdown("stdin close");
});
process.on("SIGTERM", () => {
  void shutdown("SIGTERM");
});
process.on("SIGINT", () => {
  void shutdown("SIGINT");
});
