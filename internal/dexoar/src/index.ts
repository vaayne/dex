import readline from "node:readline";
import crypto from "node:crypto";
import { managedPackage, executableTarget, writesSharedPrefix } from "./managed";
import {
  defaultRuntimes,
  createRuntimeRegistry,
  createPiRuntime,
  installedSessionCapabilities,
  type InstallationSnapshot,
  type AvailableInstallation,
  type Runtime,
  type Session,
  type SessionOptions,
} from "@botiverse/oar";

const runtimesRegistry = createRuntimeRegistry(
  defaultRuntimes
    .list()
    .map((rt) =>
      rt.id === "pi" ? createPiRuntime({ execution: "subprocess", command: "pi" }) : rt,
    ),
);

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

declare const __OAR_VERSION__: string;
const OAR_VERSION = typeof __OAR_VERSION__ === "string" ? __OAR_VERSION__ : "unknown";
const sessions = new Map<string, ActiveSession>();
const openingHandles = new Map<string, { canceled: boolean; done: Promise<void> }>();
const activeLogins = new Map<string, AbortController>();
let shuttingDown = false;

function send(msg: Record<string, unknown>): void {
  process.stdout.write(
    `${JSON.stringify(msg, (_key, v) => (typeof v === "bigint" ? v.toString() : v))}\n`,
  );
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

function strParam(params: Record<string, unknown>, key: string): string | undefined {
  const value = params[key];
  return typeof value === "string" && value.length > 0 ? value : undefined;
}

function timeoutParam(params: Record<string, unknown>, fallback: number): number {
  return typeof params.timeoutMs === "number" ? params.timeoutMs : fallback;
}

function requireMethod<K extends keyof Session>(
  active: ActiveSession,
  name: K,
): NonNullable<Session[K]> {
  const fn = active.session[name];
  if (typeof fn !== "function") {
    throw new Error(`runtime ${active.runtimeId} session does not support ${String(name)}`);
  }
  return fn as NonNullable<Session[K]>;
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
      compact: typeof session.compact === "function",
      configure: typeof session.configure === "function",
      stopTask: typeof session.stopTask === "function",
      contextBreakdown: typeof session.contextBreakdown === "function",
      resources: typeof session.resources === "function",
    },
  };
}

async function lifecycle(rt: Runtime, inst: InstallationSnapshot | null) {
  const actions: string[] = [];
  if (inst?.kind === "not_found" && rt.install) actions.push("install");
  if (inst?.kind === "available") {
    if (rt.login) actions.push("login");
    if (rt.logout) actions.push("logout");
  }
  if (
    inst?.kind === "available" ||
    (inst?.kind === "unsupported" && inst.code === "version_unsupported")
  ) {
    if (inst.via === "bundled") return { actions, source: "bundled" };
    if (rt.checkUpdate) actions.push("check");
    const version = inst.kind === "available" ? inst.version : inst.installedVersion;
    const managed = await managedPackage(rt.id, inst.command);
    const { source, target } = managed
      ? { source: "managed", target: managed.target }
      : executableTarget(rt.id, inst.command, version);
    if (
      target &&
      rt.upgrade &&
      (rt.id !== "opencode" || /^(?:opencode\s+)?v?2\./.test(version ?? ""))
    )
      actions.push("upgrade");
    if (managed?.remove) actions.push("uninstall");
    return { actions, source, target, managed };
  }
  return { actions };
}

const operations = new Map<string, string>();
const starting = new Map<symbol, string>();

async function dispatch(method: string, params: Record<string, unknown>) {
  const id = strParam(params, "runtimeId") ?? "";
  if (method === "session.open") {
    if (operations.has(id) && operations.get(id) !== "runtime.check")
      throw new Error("Runtime setup in progress");
    const key = Symbol();
    starting.set(key, id);
    try {
      return await handleMethod(method, params);
    } finally {
      starting.delete(key);
    }
  }
  if (
    ![
      "runtime.install",
      "runtime.login",
      "runtime.logout",
      "runtime.upgrade",
      "runtime.check",
      "runtime.uninstall",
    ].includes(method)
  )
    return handleMethod(method, params);
  if (
    operations.has(id) ||
    (writesSharedPrefix(id, method) &&
      [...operations].some(([other, op]) => writesSharedPrefix(other, op))) ||
    (method !== "runtime.check" &&
      ([...starting.values()].includes(id) ||
        [...sessions.values()].some((s) => s.runtimeId === id)))
  )
    return { runtimeId: id, result: { kind: "busy" } };
  operations.set(id, method);
  try {
    return await handleMethod(method, params);
  } finally {
    operations.delete(id);
  }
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
      const timeoutMs = timeoutParam(params, 15000);
      const runtimes = targetRuntimes(params.runtimeId);
      const rows = await Promise.all(
        runtimes.map(async (rt) => {
          try {
            const installation = rt.installation ? await rt.installation({ timeoutMs }) : null;
            const capabilities =
              installation && installation.kind === "available"
                ? installedSessionCapabilities(rt, installation)
                : null;
            const { actions, source, target } = await lifecycle(rt, installation);
            return { runtimeId: rt.id, installation, capabilities, actions, source, target };
          } catch (err) {
            return { runtimeId: rt.id, error: err instanceof Error ? err.message : String(err) };
          }
        }),
      );
      return rows;
    }

    case "runtime.accountStatus": {
      const timeoutMs = timeoutParam(params, 10000);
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
      return rows;
    }

    case "runtime.accountUsage": {
      const timeoutMs = timeoutParam(params, 15000);
      const rt = getRuntime(strParam(params, "runtimeId") ?? "");
      if (!rt.accountUsage) {
        return { runtimeId: rt.id, accountUsage: { kind: "unsupported" } };
      }
      const inst = await probeAvailable(rt, timeoutMs);
      const accountUsage = await rt.accountUsage(inst, { timeoutMs });
      return { runtimeId: rt.id, accountUsage };
    }

    case "runtime.models": {
      const cwd = strParam(params, "cwd") ?? process.cwd();
      const timeoutMs = timeoutParam(params, 30000);
      const rt = getRuntime(strParam(params, "runtimeId") ?? "");
      if (!rt.listModels) {
        return { runtimeId: rt.id, models: { kind: "unsupported" } };
      }
      const inst = await probeAvailable(rt, timeoutMs);
      const models = await rt.listModels(inst, { cwd, timeoutMs });
      return { runtimeId: rt.id, models };
    }

    case "runtime.logout":
    case "runtime.check":
    case "runtime.upgrade":
    case "runtime.uninstall": {
      const rt = getRuntime(strParam(params, "runtimeId") ?? "");
      const inst = await rt.installation?.({ timeoutMs: 15000 });
      const unsupported = { runtimeId: rt.id, result: { kind: "unsupported" } };
      if (
        !inst ||
        !(
          inst.kind === "available" ||
          (inst.kind === "unsupported" && inst.code === "version_unsupported")
        )
      )
        return unsupported;
      const current = await lifecycle(rt, inst);
      if (!current.actions.includes(method.slice("runtime.".length))) return unsupported;
      if (
        (method === "runtime.upgrade" || method === "runtime.uninstall") &&
        params.target !== current.target
      )
        return unsupported;
      if (method === "runtime.uninstall") {
        if (!current.managed?.remove) return unsupported;
        await current.managed.remove();
        return { runtimeId: rt.id, result: { kind: "uninstalled" } };
      }
      const result =
        method === "runtime.logout" && inst.kind === "available"
          ? await rt.logout?.(inst)
          : method === "runtime.check"
            ? await rt.checkUpdate?.(inst)
            : method === "runtime.upgrade" && inst.via === "executable"
              ? await rt.upgrade?.(inst)
              : undefined;
      if (!result) return unsupported;
      const { kind } = result;
      return {
        runtimeId: rt.id,
        result: {
          kind,
          reason: "reason" in result ? result.reason : undefined,
          ...(result.kind === "ok"
            ? { latest: result.latest, updateAvailable: result.updateAvailable }
            : {}),
          ...(result.kind === "upgraded" ? { latest: result.to } : {}),
        },
      };
    }
    case "runtime.install": {
      const timeoutMs = timeoutParam(params, 600000);
      const line = strParam(params, "line");
      const rt = getRuntime(strParam(params, "runtimeId") ?? "");
      if (!rt.install) {
        return { runtimeId: rt.id, result: { kind: "unsupported", reason: "configuration" } };
      }
      const handleId = strParam(params, "handleId");
      if ((await rt.installation?.({ timeoutMs: 15000 }))?.kind !== "not_found")
        return { runtimeId: rt.id, result: { kind: "unsupported" } };
      const result = await rt.install({
        timeoutMs,
        ...(line ? { line } : {}),
        onProgress: ({ stageIndex, totalStages, phase, completed, total, unit }) => {
          if (handleId)
            notify("session.event", {
              handleId,
              sessionId: handleId,
              event: {
                kind: "install_progress",
                stageIndex,
                totalStages,
                phase,
                completed,
                total,
                unit,
              },
            });
        },
      });
      return { runtimeId: rt.id, result };
    }

    case "runtime.login": {
      const timeoutMs = timeoutParam(params, 600000);
      const openBrowser = typeof params.openBrowser === "boolean" ? params.openBrowser : false;
      const loginId = strParam(params, "handleId") ?? crypto.randomUUID();
      const rt = getRuntime(strParam(params, "runtimeId") ?? "");
      if (!rt.login) {
        return {
          runtimeId: rt.id,
          result: { kind: "unsupported", reason: "unsupported_installation" },
        };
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
              notify("session.event", {
                handleId: loginId,
                sessionId: loginId,
                event: { kind: "login_event", event },
              });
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
          return { runtimeId: rt.id, result: { kind: "manual" } };
        }
        return { runtimeId: rt.id, result };
      } catch (err) {
        if (manualRequired) {
          return { runtimeId: rt.id, result: { kind: "manual" } };
        }
        throw err;
      } finally {
        activeLogins.delete(loginId);
      }
    }

    case "runtime.login.cancel": {
      const controller = activeLogins.get(strParam(params, "handleId") ?? "");
      if (controller) {
        controller.abort();
      }
      return { ok: true };
    }

    case "session.open": {
      const cwd = strParam(params, "cwd");
      if (!cwd) throw new Error("cwd is required");
      const rt = getRuntime(strParam(params, "runtimeId") ?? "");
      const handleId = strParam(params, "handleId") ?? crypto.randomUUID();
      if (sessions.has(handleId) || openingHandles.has(handleId)) {
        throw new Error(`handleId already active: ${handleId}`);
      }
      let markDone!: () => void;
      const entry = {
        canceled: false,
        done: new Promise<void>((resolve) => {
          markDone = resolve;
        }),
      };
      // Register before awaiting installation probes so an early session.close
      // cancels this open before rt.session can spawn a writer.
      openingHandles.set(handleId, entry);
      try {
        const inst = await probeAvailable(rt);
        if (entry.canceled || shuttingDown || sessions.has(handleId)) {
          throw new Error("session open canceled");
        }
        let forkOpt: { through?: string } | undefined;
        if (params.fork && typeof params.fork === "object" && !Array.isArray(params.fork)) {
          const through = strParam(params.fork as Record<string, unknown>, "through");
          forkOpt = through ? { through } : {};
        }
        const model = strParam(params, "model");
        const effort = strParam(params, "effort");
        const resume = strParam(params, "resume");
        const appendSystemPrompt = strParam(params, "appendSystemPrompt");
        const opts: SessionOptions = {
          cwd,
          ...(model ? { model } : {}),
          ...(effort ? { effort } : {}),
          ...(resume ? { resume } : {}),
          ...(forkOpt ? { fork: forkOpt } : {}),
          ...(appendSystemPrompt ? { appendSystemPrompt } : {}),
          ...(Array.isArray(params.mcpServers) && params.mcpServers.length > 0
            ? { mcpServers: params.mcpServers as SessionOptions["mcpServers"] }
            : {}),
          retainedRecords:
            typeof params.retainedRecords === "number" &&
            Number.isInteger(params.retainedRecords) &&
            params.retainedRecords > 0
              ? params.retainedRecords
              : 500,
        };
        const session = await rt.session(inst, opts);
        if (entry.canceled || shuttingDown || sessions.has(handleId)) {
          await session.dispose();
          throw new Error("session open canceled");
        }
        const unsubscribe = session.events((event) => {
          notify("session.event", { handleId, sessionId: session.id, event });
        });
        sessions.set(handleId, { handleId, runtimeId: rt.id, session, unsubscribe });
        return {
          handleId,
          sessionId: session.id,
          runtimeId: rt.id,
          capabilities: serializeCapabilities(rt, inst, session),
        };
      } finally {
        openingHandles.delete(handleId);
        markDone();
      }
    }

    case "session.input": {
      const active = getSession(params.handleId);
      const text = String(params.text ?? "");
      const mode = strParam(params, "mode") ?? "input";
      const inputId = strParam(params, "inputId");
      const images =
        Array.isArray(params.images) && params.images.length > 0
          ? (params.images as NonNullable<Parameters<Session["prompt"]>[1]>["images"])
          : undefined;
      const opts =
        inputId || images
          ? { ...(inputId ? { inputId } : {}), ...(images ? { images } : {}) }
          : undefined;
      if (mode === "steer") {
        return await requireMethod(active, "steer").call(active.session, text, opts);
      }
      return await active.session.prompt(text, opts);
    }

    case "session.configure": {
      const active = getSession(params.handleId);
      const model = strParam(params, "model");
      const effort = strParam(params, "effort");
      return await requireMethod(active, "configure").call(active.session, {
        ...(model ? { model } : {}),
        ...(effort ? { effort } : {}),
      });
    }

    case "session.stopTask": {
      const active = getSession(params.handleId);
      const taskId = strParam(params, "taskId");
      if (!taskId) throw new Error("taskId is required");
      return await requireMethod(active, "stopTask").call(active.session, taskId);
    }

    case "session.compact": {
      const active = getSession(params.handleId);
      return await requireMethod(active, "compact").call(active.session, {
        timeoutMs: timeoutParam(params, 60000),
      });
    }

    case "session.abort": {
      const active = getSession(params.handleId);
      return await active.session.abort();
    }

    case "session.status": {
      const active = getSession(params.handleId);
      return active.session.status();
    }

    case "session.contextBreakdown": {
      const active = getSession(params.handleId);
      return await requireMethod(active, "contextBreakdown").call(active.session);
    }

    case "session.resources": {
      const active = getSession(params.handleId);
      return await requireMethod(active, "resources").call(active.session);
    }

    case "session.close": {
      const handleId = typeof params.handleId === "string" ? params.handleId : "";
      const opening = handleId ? openingHandles.get(handleId) : undefined;
      if (opening) {
        opening.canceled = true;
        await opening.done;
        const late = sessions.get(handleId);
        if (late) {
          late.unsubscribe();
          try {
            await late.session.dispose();
          } finally {
            sessions.delete(late.handleId);
          }
        }
        return { ok: true, handleId };
      }
      const active = getSession(params.handleId);
      active.unsubscribe();
      try {
        await active.session.dispose();
      } finally {
        sessions.delete(active.handleId);
      }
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
  for (const entry of openingHandles.values()) {
    entry.canceled = true;
  }
  await Promise.allSettled([...openingHandles.values()].map((entry) => entry.done));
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
  void dispatch(req.method, req.params ?? {}).then(
    (result) => {
      if (req.id !== undefined) sendResult(id, result);
    },
    (err) => {
      const message = err instanceof Error ? err.message : String(err);
      const data: Record<string, unknown> = {};
      if (err instanceof Error && err.name) data.name = err.name;
      if (err && typeof err === "object" && "code" in err)
        data.code = (err as { code: unknown }).code;
      if (
        err &&
        typeof err === "object" &&
        "reason" in err &&
        typeof (err as { reason: unknown }).reason === "string"
      )
        data.reason = (err as { reason: string }).reason;
      if (req.id !== undefined)
        sendError(id, -32000, message, Object.keys(data).length > 0 ? data : undefined);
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
