import readline from "node:readline";
import crypto from "node:crypto";
import {
  antigravityRuntime,
  claudeRuntime,
  codebuddyRuntime,
  codexRuntime,
  createPiRuntime,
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
  createPiRuntime({ execution: "subprocess", command: "pi" }),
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
const activeLogins = new Map<string, AbortController>();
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
  process.stderr.write(`[dex-oar] ${msg}\n`);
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
      contextBreakdown: typeof session.contextBreakdown === "function",
      resources: typeof session.resources === "function",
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

    case "runtime.install": {
      const runtimeId = String(params.runtimeId ?? "");
      const timeoutMs = typeof params.timeoutMs === "number" ? params.timeoutMs : 600000;
      const line = typeof params.line === "string" && params.line ? params.line : undefined;
      const rt = getRuntime(runtimeId);
      if (!rt.install) {
        return safeJson({ runtimeId: rt.id, result: { kind: "unsupported", reason: "configuration" } });
      }
      const result = await rt.install({ timeoutMs, ...(line ? { line } : {}) });
      return safeJson({ runtimeId: rt.id, result });
    }

    case "runtime.login": {
      const runtimeId = String(params.runtimeId ?? "");
      const timeoutMs = typeof params.timeoutMs === "number" ? params.timeoutMs : 600000;
      const openBrowser = typeof params.openBrowser === "boolean" ? params.openBrowser : false;
      const loginId = typeof params.handleId === "string" && params.handleId ? params.handleId : crypto.randomUUID();
      const rt = getRuntime(runtimeId);
      if (!rt.login) {
        return safeJson({ runtimeId: rt.id, result: { kind: "unsupported", reason: "unsupported_installation" } });
      }
      const inst = await probeAvailable(rt);
      const controller = new AbortController();
      activeLogins.set(loginId, controller);
      let manualRequired = false;
      try {
        const result = await rt.login(
          inst,
          {
            signal: controller.signal,
            onEvent: (event) => {
              notify("session.event", { handleId: loginId, sessionId: loginId, event: safeJson({ kind: "login_event", event }) });
            },
            prompt: () => {
              manualRequired = true;
              controller.abort();
              return Promise.reject(new Error("manual login required"));
            },
          },
          { openBrowser, timeoutMs },
        );
        if (manualRequired) {
          return safeJson({ runtimeId: rt.id, result: { kind: "manual" } });
        }
        return safeJson({ runtimeId: rt.id, result });
      } catch (err) {
        if (manualRequired) {
          return safeJson({ runtimeId: rt.id, result: { kind: "manual" } });
        }
        throw err;
      } finally {
        activeLogins.delete(loginId);
      }
    }

    case "runtime.login.cancel": {
      const handleId = typeof params.handleId === "string" ? params.handleId : "";
      const controller = activeLogins.get(handleId);
      if (controller) {
        controller.abort();
      }
      return { ok: true };
    }

    case "session.open": {
      const runtimeId = String(params.runtimeId ?? "");
      const cwd = String(params.cwd ?? "");
      if (!cwd) throw new Error("cwd is required");
      const rt = getRuntime(runtimeId);
      const inst = await probeAvailable(rt);
      const forkOpt =
        params.fork === true
          ? {}
          : params.fork && typeof params.fork === "object" && !Array.isArray(params.fork)
            ? (() => {
                const through = (params.fork as Record<string, unknown>).through;
                return typeof through === "string" && through ? { through } : {};
              })()
            : undefined;
      const opts: SessionOptions = {
        cwd,
        ...(typeof params.model === "string" && params.model ? { model: params.model } : {}),
        ...(typeof params.effort === "string" && params.effort ? { effort: params.effort } : {}),
        ...(typeof params.resume === "string" && params.resume ? { resume: params.resume } : {}),
        ...(forkOpt ? { fork: forkOpt } : {}),
        ...(typeof params.appendSystemPrompt === "string" && params.appendSystemPrompt
          ? { appendSystemPrompt: params.appendSystemPrompt }
          : {}),
        ...(Array.isArray(params.mcpServers) && params.mcpServers.length > 0
          ? { mcpServers: params.mcpServers as SessionOptions["mcpServers"] }
          : {}),
        ...(params.env && typeof params.env === "object" && !Array.isArray(params.env)
          ? { env: params.env as SessionOptions["env"] }
          : {}),
        retainedRecords:
          typeof params.retainedRecords === "number" &&
          Number.isInteger(params.retainedRecords) &&
          params.retainedRecords > 0
            ? params.retainedRecords
            : 500,
      };
      const session = await rt.session(inst, opts);
      const handleId =
        typeof params.handleId === "string" && params.handleId
          ? params.handleId
          : crypto.randomUUID();
      if (sessions.has(handleId)) {
        await session.dispose();
        throw new Error(`handleId already active: ${handleId}`);
      }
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
      const inputId = typeof params.inputId === "string" && params.inputId ? params.inputId : undefined;
      const images =
        Array.isArray(params.images) && params.images.length > 0
          ? (params.images as NonNullable<Parameters<Session["prompt"]>[1]>["images"])
          : undefined;
      const opts = inputId || images ? { ...(inputId ? { inputId } : {}), ...(images ? { images } : {}) } : undefined;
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

    case "session.withdraw": {
      const active = getSession(params.handleId);
      if (!active.session.withdraw) {
        throw new Error(`runtime ${active.runtimeId} session does not support withdraw`);
      }
      const inputId = typeof params.inputId === "string" ? params.inputId : "";
      if (!inputId) throw new Error("inputId is required");
      return safeJson(await active.session.withdraw(inputId));
    }

    case "session.configure": {
      const active = getSession(params.handleId);
      if (!active.session.configure) {
        throw new Error(`runtime ${active.runtimeId} session does not support configure`);
      }
      const config = {
        ...(typeof params.model === "string" && params.model ? { model: params.model } : {}),
        ...(typeof params.effort === "string" && params.effort ? { effort: params.effort } : {}),
      };
      return safeJson(await active.session.configure(config));
    }

    case "session.stopTask": {
      const active = getSession(params.handleId);
      if (!active.session.stopTask) {
        throw new Error(`runtime ${active.runtimeId} session does not support stopTask`);
      }
      const taskId = typeof params.taskId === "string" ? params.taskId : "";
      if (!taskId) throw new Error("taskId is required");
      return safeJson(await active.session.stopTask(taskId));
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

    case "session.status": {
      const active = getSession(params.handleId);
      return safeJson(active.session.status());
    }

    case "session.contextBreakdown": {
      const active = getSession(params.handleId);
      if (typeof active.session.contextBreakdown !== "function") {
        throw new Error(`runtime ${active.runtimeId} session does not support contextBreakdown`);
      }
      return safeJson(await active.session.contextBreakdown());
    }

    case "session.resources": {
      const active = getSession(params.handleId);
      if (typeof active.session.resources !== "function") {
        throw new Error(`runtime ${active.runtimeId} session does not support resources`);
      }
      return safeJson(await active.session.resources());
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
  for (const controller of activeLogins.values()) {
    controller.abort();
  }
  activeLogins.clear();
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
      const data: Record<string, unknown> = {};
      if (err instanceof Error && err.name) data.name = err.name;
      if (err && typeof err === "object" && "code" in err) data.code = (err as { code: unknown }).code;
      if (req.id !== undefined) sendError(id, -32000, message, Object.keys(data).length > 0 ? data : undefined);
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
