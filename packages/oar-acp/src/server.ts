import { randomUUID } from "node:crypto";
import { mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import {
  defaultRuntimes,
  installedSessionCapabilities,
  SessionNotFoundError,
  type Event,
  type InstallationSnapshot,
  type McpServer,
  type ModelEntry,
  type RefusedSessionOptions,
  type Runtime,
  type Session,
  type SessionOptions,
  type ToolOutputPart,
} from "@botiverse/oar";
import {
  createStdioServer,
  JsonRpcErrorCode,
  type JsonRpcInbound,
  type JsonRpcRequest,
  type JsonRpcId,
  type StdioServer,
} from "./protocol.js";

type RecordValue = Record<string, unknown>;
type SessionState = {
  session: Session;
  acpSessionId: string;
  hasPrompted: boolean;
  cwd: string;
  model?: string;
  effort?: string;
  systemPrompt?: string;
  appendSystemPrompt?: string;
  mcpServers?: McpServer[];
};

const modeId = "full-access";
const modeName = "Full access";
const modeDescription = "无原生工具权限审批、Codex 无沙箱。";

const AcpErrorCode = {
  AuthRequired: -32000,
  RuntimeUnavailable: -32001,
  SessionNotFound: -32002,
} as const;

export interface OarServer {
  readonly server: StdioServer;
  readonly close: () => Promise<void>;
}

export interface OarServerOptions {
  readonly input?: NodeJS.ReadableStream;
  readonly output?: NodeJS.WritableStream;
  readonly resolveRuntime?: (runtimeName: string) => Runtime;
  readonly getCapabilities?: (
    runtime: Runtime,
    installation: Extract<InstallationSnapshot, { kind: "available" }>,
  ) => ReturnType<typeof installedSessionCapabilities>;
  readonly onError?: (error: unknown) => void;
  readonly aliasFile?: string;
}

export function createOarServer(runtimeName: string, options: OarServerOptions = {}): OarServer {
  const resolveRuntime = options.resolveRuntime ?? ((name: string) => defaultRuntimes.require(name));
  const getCapabilities = options.getCapabilities ?? installedSessionCapabilities;
  const aliasFile = options.aliasFile ?? defaultAliasFile();
  const reportError =
    options.onError ??
    ((error: unknown) => {
      process.stderr.write(`oar-acp: ${error instanceof Error ? error.message : String(error)}\n`);
    });
  const sessions = new Map<string, SessionState>();
  let runtime: Runtime | undefined;
  let installation: Extract<InstallationSnapshot, { kind: "available" }> | undefined;
  let capabilities: ReturnType<typeof installedSessionCapabilities> | undefined;
  let models: readonly ModelEntry[] = [];
  let closing = false;

  const closeSessions = async (): Promise<void> => {
    if (closing) return;
    closing = true;
    const uniqueSessions = new Set([...sessions.values()].map(({ session }) => session));
    await Promise.allSettled([...uniqueSessions].map((session) => session.dispose()));
    sessions.clear();
  };

  const server = createStdioServer({
    input: options.input,
    output: options.output,
    onMessage: async (message, transport) => {
      await handleMessage(message, transport);
    },
    onClose: closeSessions,
    onError: reportError,
  });

  async function handleMessage(message: JsonRpcInbound, transport: StdioServer): Promise<void> {
    if (!("id" in message)) {
      if (message.method !== "session/cancel") return;
      try {
        await cancelSession(message.params);
      } catch (error) {
        reportError(error);
      }
      return;
    }
    try {
      const result = await dispatch(message, transport);
      transport.write({ jsonrpc: "2.0", id: message.id, result });
    } catch (error) {
      const detail = error instanceof Error ? error.message : String(error);
      const code = error instanceof ProtocolError ? error.code : JsonRpcErrorCode.InternalError;
      transport.writeError(message.id, code, detail);
    }
  }

  async function dispatch(request: JsonRpcRequest, transport: StdioServer): Promise<unknown> {
    switch (request.method) {
      case "initialize":
        return initialize(request.params);
      case "session/new":
        return openSession(request.params, false, transport);
      case "session/resume":
        return openSession(request.params, true, transport);
      case "session/prompt":
        return promptSession(request.params, transport);
      case "session/cancel":
        return cancelSession(request.params);
      case "session/set_config_option":
        return setConfigOption(request.params);
      case "session/set_mode":
        return setMode(request.params);
      default:
        throw new ProtocolError(JsonRpcErrorCode.MethodNotFound, `Method not found: ${request.method}`);
    }
  }

  async function initialize(raw: unknown): Promise<unknown> {
    void raw;
    if (runtime !== undefined && installation !== undefined && capabilities !== undefined) {
      return initializeResult();
    }
    if (Number(process.versions.node.split(".")[0]) < 24) {
      throw new ProtocolError(AcpErrorCode.RuntimeUnavailable, "Node.js 24 or newer is required");
    }
    try {
      runtime = resolveRuntime(runtimeName);
    } catch {
      throw new ProtocolError(AcpErrorCode.RuntimeUnavailable, "The requested OAR runtime is unsupported");
    }
    const snapshot = await runtime.installation?.();
    if (snapshot === undefined || snapshot.kind !== "available") {
      throw new ProtocolError(AcpErrorCode.RuntimeUnavailable, installationMessage(snapshot));
    }
    installation = snapshot;
    if (runtime.authStatus !== undefined) {
      const auth = await runtime.authStatus(installation);
      if (auth.kind === "logged_out") {
        throw new ProtocolError(AcpErrorCode.AuthRequired, "The OAR runtime is not logged in");
      }
      if (auth.kind === "unknown") {
        throw new ProtocolError(AcpErrorCode.RuntimeUnavailable, auth.detail ?? "The OAR login state is unavailable");
      }
    }
    capabilities = getCapabilities(runtime, installation);
    if (runtime.listModels !== undefined) {
      const listed = await runtime.listModels(installation, { cwd: process.cwd() });
      if (listed.kind === "unauthenticated") {
        throw new ProtocolError(AcpErrorCode.AuthRequired, listed.detail ?? "The OAR runtime is not logged in");
      }
      if (listed.kind === "unsupported") {
        throw new ProtocolError(AcpErrorCode.RuntimeUnavailable, listed.reason);
      }
      models = listed.models;
    }
    return initializeResult();
  }

  function initializeResult(): RecordValue {
    const refused = capabilities?.refusedSessionOptions ?? {};
    const session: RecordValue = { prompt: {}, resume: {} };
    const transports = capabilities?.mcpTransports ?? [];
    if (refused.mcpServers === undefined && transports.length > 0) {
      const mcp: RecordValue = {};
      if (transports.includes("stdio")) mcp.stdio = {};
      if (transports.includes("http")) mcp.http = {};
      if (Object.keys(mcp).length > 0) session.mcp = mcp;
    }
    if (refused.appendSystemPrompt === undefined) {
      session.systemPrompt = {};
    }
    return {
      protocolVersion: 2,
      capabilities: { session },
      runtime: runtime?.id,
      configOptions: configOptions(),
    };
  }

  function configOptions(state?: SessionState): unknown[] {
    const options: unknown[] = [];
    const available = models.filter((m) => !m.disabled);
    if (available.length > 0) {
      const currentModel = state?.model ?? available.find((m) => m.default)?.id;
      options.push({
        configId: "model",
        category: "model",
        type: "select",
        options: available.map(modelOption),
        ...(currentModel === undefined ? {} : { currentValue: currentModel }),
      });
      const selectedModel = available.find((m) => m.id === currentModel);
      const efforts = selectedModel?.effortLevels?.length
        ? [...selectedModel.effortLevels]
        : [...new Set(available.flatMap((m) => m.effortLevels ?? []))];
      if (efforts.length > 0) {
        options.push({
          configId: "thought_level",
          category: "thought_level",
          type: "select",
          options: efforts.map((value) => ({ value, name: value })),
          ...(state?.effort === undefined ? {} : { currentValue: state.effort }),
        });
      }
    }
    options.push({
      configId: "mode",
      category: "mode",
      type: "select",
      options: [{ value: modeId, name: modeName, description: modeDescription }],
      currentValue: modeId,
    });
    return options;
  }

  async function openSession(raw: unknown, resume: boolean, transport: StdioServer): Promise<RecordValue> {
    const params = object(raw);
    ensureReady();
    const requestedId = stringValue(params.sessionId);
    if (resume && !requestedId) {
      throw new ProtocolError(JsonRpcErrorCode.InvalidParams, "sessionId is required for session/resume");
    }
    if (resume && requestedId) {
      const existing = sessions.get(requestedId);
      if (existing) {
        update(transport, existing.acpSessionId, { sessionUpdate: "state_update", state: "idle" });
        return { sessionId: existing.acpSessionId, configOptions: configOptions(existing) };
      }
    }
    const cwd = stringValue(params.cwd) ?? process.cwd();
    const refused = capabilities?.refusedSessionOptions ?? {};
    const resumeId = resume && requestedId ? (readSessionAliases(aliasFile)[requestedId] ?? requestedId) : undefined;
    const options = { cwd, ...sessionOptions(params, resumeId, refused) } as SessionOptions;
    let session: Session;
    try {
      session = await runtime!.session(installation!, options);
    } catch (error) {
      if (error instanceof SessionNotFoundError) {
        throw new ProtocolError(AcpErrorCode.SessionNotFound, error.message);
      }
      throw error;
    }
    const acpSessionId = resume && requestedId ? requestedId : session.id;
    const state: SessionState = {
      session,
      acpSessionId,
      hasPrompted: resume,
      cwd,
      model: options.model,
      effort: options.effort,
      systemPrompt: options.systemPrompt,
      appendSystemPrompt: options.appendSystemPrompt,
      mcpServers: options.mcpServers ? [...options.mcpServers] : undefined,
    };
    sessions.set(acpSessionId, state);
    if (session.id !== acpSessionId) {
      sessions.set(session.id, state);
    }
    if (resume) {
      update(transport, state.acpSessionId, { sessionUpdate: "state_update", state: "idle" });
    }
    return { sessionId: state.acpSessionId, configOptions: configOptions(state) };
  }

  async function promptSession(raw: unknown, transport: StdioServer): Promise<RecordValue> {
    const params = object(raw);
    const state = sessionState(params);
    const text = promptText(params.prompt);
    const userMessageId = randomUUID();
    const fallbackMessageId = randomUUID();
    const fallbackThoughtId = randomUUID();
    const ended = new Promise<RecordValue>((resolve, reject) => {
      let settled = false;
      let unsubscribe = () => {};
      const settle = (fn: () => void) => {
        if (settled) return;
        settled = true;
        unsubscribe();
        fn();
      };
      const finish = (stopReason: string, errorDetail?: RecordValue) => {
        settle(() => {
          update(transport, state.acpSessionId, {
            sessionUpdate: "state_update",
            state: "idle",
            stopReason,
            ...(errorDetail === undefined ? {} : { error: errorDetail }),
          });
          resolve({
            messageId: userMessageId,
            stopReason,
            ...(errorDetail === undefined ? {} : { error: errorDetail }),
          });
        });
      };
      const fail = (error: unknown) => {
        settle(() => reject(error));
      };
      unsubscribe = state.session.events((event) => {
        if (event.sessionId !== state.session.id) return;
        projectEvent(event, state.acpSessionId, fallbackMessageId, fallbackThoughtId, transport, finish, fail);
      });
      update(transport, state.acpSessionId, { sessionUpdate: "state_update", state: "running" });
      void state.session.prompt(text).then(
        (outcome) => {
          if (outcome.kind === "rejected") {
            fail(new Error(outcome.reason));
          } else {
            state.hasPrompted = true;
          }
        },
        (error: unknown) => {
          fail(error);
        },
      );
    });
    return ended;
  }

  async function cancelSession(raw: unknown): Promise<RecordValue> {
    const state = sessionState(object(raw));
    await state.session.abort();
    return {};
  }

  async function setConfigOption(raw: unknown): Promise<RecordValue> {
    const params = object(raw);
    const state = sessionState(params);
    const configId = stringValue(params.configId);
    const value = stringValue(params.value);
    if (!configId || !value) {
      throw new ProtocolError(JsonRpcErrorCode.InvalidParams, "configId and value are required");
    }
    if (configId === "mode") {
      if (value !== modeId) {
        throw new ProtocolError(JsonRpcErrorCode.InvalidParams, `Unsupported mode: ${value}`);
      }
      return { configOptions: configOptions(state) };
    }
    if (configId === "model") state.model = value;
    else if (configId === "thought_level") state.effort = value;
    else throw new ProtocolError(JsonRpcErrorCode.InvalidParams, `Unsupported config option: ${configId}`);

    const previousId = state.session.id;
    const reopened = await runtime!.session(installation!, {
      cwd: state.cwd,
      ...(state.hasPrompted ? { resume: previousId } : {}),
      ...(state.model === undefined ? {} : { model: state.model }),
      ...(state.effort === undefined ? {} : { effort: state.effort }),
      ...(state.systemPrompt === undefined ? {} : { systemPrompt: state.systemPrompt }),
      ...(state.appendSystemPrompt === undefined ? {} : { appendSystemPrompt: state.appendSystemPrompt }),
      ...(state.mcpServers === undefined ? {} : { mcpServers: state.mcpServers }),
    });
    await state.session.dispose();
    state.session = reopened;
    sessions.set(state.acpSessionId, state);
    sessions.set(previousId, state);
    sessions.set(reopened.id, state);
    if (reopened.id !== state.acpSessionId) {
      writeSessionAlias(aliasFile, state.acpSessionId, reopened.id);
    }
    return { configOptions: configOptions(state) };
  }

  async function setMode(raw: unknown): Promise<RecordValue> {
    const mode = stringValue(object(raw).modeId);
    if (mode !== modeId) {
      throw new ProtocolError(JsonRpcErrorCode.InvalidParams, `Unsupported mode: ${mode ?? ""}`);
    }
    return { currentModeId: modeId };
  }

  function sessionState(params: RecordValue): SessionState {
    const state = sessions.get(stringValue(params.sessionId) ?? "");
    if (!state) throw new ProtocolError(JsonRpcErrorCode.InvalidParams, "Unknown sessionId");
    return state;
  }

  function ensureReady(): void {
    if (!runtime || !installation) {
      throw new ProtocolError(JsonRpcErrorCode.InvalidRequest, "initialize is required");
    }
  }

  return { server, close: closeSessions };
}

function projectEvent(
  event: Event,
  sessionId: string,
  fallbackMessageId: string,
  fallbackThoughtId: string,
  transport: StdioServer,
  finish: (stopReason: string, errorDetail?: RecordValue) => void,
  reject: (error: unknown) => void,
): void {
  switch (event.kind) {
    case "text_delta":
      update(transport, sessionId, {
        sessionUpdate: "agent_message_chunk",
        messageId: event.messageId || fallbackMessageId,
        content: { type: "text", text: event.text },
      });
      break;
    case "reasoning":
      if (event.content.kind === "text") {
        update(transport, sessionId, {
          sessionUpdate: "agent_thought_chunk",
          messageId: event.messageId || fallbackThoughtId,
          content: { type: "text", text: event.content.text },
        });
      }
      break;
    case "tool_call_started": {
      const rawInput = parseJson(event.input);
      update(transport, sessionId, {
        sessionUpdate: "tool_call",
        toolCallId: event.callId,
        title: event.tool,
        name: event.toolName ?? event.tool,
        kind: "other",
        status: "in_progress",
        ...(rawInput === undefined ? {} : { rawInput }),
      });
      break;
    }
    case "tool_call_input": {
      const rawInput = parseJson(event.input);
      update(transport, sessionId, {
        sessionUpdate: "tool_call_update",
        toolCallId: event.callId,
        ...(rawInput === undefined ? {} : { rawInput }),
      });
      break;
    }
    case "tool_call_progress":
      if (event.output !== undefined) {
        update(transport, sessionId, {
          sessionUpdate: "tool_call_update",
          toolCallId: event.callId,
          content: [{ type: "content", content: { type: "text", text: event.output } }],
        });
      }
      if (event.outputDelta) {
        update(transport, sessionId, {
          sessionUpdate: "tool_call_content_chunk",
          toolCallId: event.callId,
          content: { type: "content", content: { type: "text", text: event.outputDelta } },
        });
      }
      break;
    case "tool_call_ended": {
      const content = toAcpToolContent(event.content);
      update(transport, sessionId, {
        sessionUpdate: "tool_call_update",
        toolCallId: event.callId,
        status: event.result === "failed" ? "failed" : "completed",
        ...(content === undefined ? {} : { content }),
      });
      break;
    }
    case "control_rejected":
      reject(new Error(event.reason));
      break;
    case "turn_ended":
      if (event.outcome.kind === "completed") {
        finish("end_turn");
      } else if (event.outcome.kind === "aborted") {
        finish("cancelled");
      } else {
        finish("error", { message: event.outcome.reason, failure: event.outcome.failure });
      }
      break;
    case "exited":
      reject(new Error(event.reason ?? `OAR process exited with code ${event.code ?? "unknown"}`));
      break;
  }
}

function update(transport: StdioServer, sessionId: string, updateValue: RecordValue): void {
  transport.write({ jsonrpc: "2.0", method: "session/update", params: { sessionId, update: updateValue } });
}

function toAcpToolContent(parts: readonly ToolOutputPart[] | undefined): RecordValue[] | undefined {
  if (!parts || parts.length === 0) return undefined;
  const blocks: RecordValue[] = [];
  for (const part of parts) {
    if (part.type === "text") {
      blocks.push({ type: "content", content: { type: "text", text: part.text } });
    } else if (part.type === "other") {
      const text = typeof part.value === "string" ? part.value : JSON.stringify(part.value);
      blocks.push({ type: "content", content: { type: "text", text } });
    }
  }
  return blocks.length > 0 ? blocks : undefined;
}

function sessionOptions(
  params: RecordValue,
  resume: string | undefined,
  refused: RefusedSessionOptions,
): RecordValue {
  const options: RecordValue = {};
  if (resume) options.resume = resume;
  if (typeof params.model === "string") options.model = params.model;
  if (typeof params.effort === "string") options.effort = params.effort;
  const parsedPrompt = parseSystemPrompt(params.systemPrompt);
  if (parsedPrompt.appendSystemPrompt && refused.appendSystemPrompt === undefined) {
    options.appendSystemPrompt = parsedPrompt.appendSystemPrompt;
  }
  if (parsedPrompt.systemPrompt && refused.systemPrompt === undefined) {
    options.systemPrompt = parsedPrompt.systemPrompt;
  }
  if (refused.mcpServers === undefined && Array.isArray(params.mcpServers)) {
    const converted = convertMcpServers(params.mcpServers);
    if (converted.length > 0) options.mcpServers = converted;
  }
  return options;
}

function parseSystemPrompt(value: unknown): { appendSystemPrompt?: string; systemPrompt?: string } {
  if (typeof value === "string") {
    return value ? { systemPrompt: value } : {};
  }
  if (!value || typeof value !== "object" || Array.isArray(value)) return {};
  const record = value as RecordValue;
  const mode = stringValue(record.mode) ?? "append";
  const text = extractTextContent(record.content);
  if (!text) return {};
  return mode === "replace" ? { systemPrompt: text } : { appendSystemPrompt: text };
}

function extractTextContent(value: unknown): string {
  if (typeof value === "string") return value;
  if (!Array.isArray(value)) return "";
  return value
    .map((part) =>
      typeof part === "object" && part !== null && (part as RecordValue).type === "text"
        ? String((part as RecordValue).text ?? "")
        : "",
    )
    .join("");
}

function convertMcpServers(rawServers: readonly unknown[]): McpServer[] {
  const result: McpServer[] = [];
  for (const item of rawServers) {
    if (!item || typeof item !== "object" || Array.isArray(item)) continue;
    const record = item as RecordValue;
    const name = stringValue(record.name);
    if (!name) continue;
    const type = stringValue(record.type);
    const url = stringValue(record.url);
    if (type === "http" && url) {
      const headers = toStringRecord(record.headers);
      result.push({
        name,
        type: "http",
        url,
        ...(headers === undefined ? {} : { headers }),
      });
      continue;
    }
    const command = stringValue(record.command);
    if (command) {
      const args = Array.isArray(record.args)
        ? record.args.filter((arg): arg is string => typeof arg === "string")
        : undefined;
      const env = toStringRecord(record.env);
      result.push({
        name,
        command,
        ...(args && args.length > 0 ? { args } : {}),
        ...(env === undefined ? {} : { env }),
      });
    }
  }
  return result;
}

function toStringRecord(value: unknown): Record<string, string> | undefined {
  if (!value) return undefined;
  const out: Record<string, string> = {};
  if (Array.isArray(value)) {
    for (const entry of value) {
      if (!entry || typeof entry !== "object" || Array.isArray(entry)) continue;
      const rec = entry as RecordValue;
      const name = stringValue(rec.name);
      const val = stringValue(rec.value);
      if (name !== undefined && val !== undefined) {
        out[name] = val;
      }
    }
  } else if (typeof value === "object") {
    for (const [key, val] of Object.entries(value as RecordValue)) {
      if (typeof val === "string") {
        out[key] = val;
      }
    }
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

function modelOption(model: ModelEntry): RecordValue {
  return { value: model.id, name: model.displayName ?? model.id };
}

function promptText(value: unknown): string {
  if (typeof value === "string") return value;
  if (!Array.isArray(value)) throw new ProtocolError(JsonRpcErrorCode.InvalidParams, "prompt is required");
  return value
    .map((part) =>
      typeof part === "object" && part !== null && (part as RecordValue).type === "text"
        ? String((part as RecordValue).text ?? "")
        : "",
    )
    .join("");
}

function object(value: unknown): RecordValue {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    throw new ProtocolError(JsonRpcErrorCode.InvalidParams, "params must be an object");
  }
  return value as RecordValue;
}

function stringValue(value: unknown): string | undefined {
  return typeof value === "string" ? value : undefined;
}

function parseJson(value: string | undefined): unknown {
  if (!value) return undefined;
  try {
    return JSON.parse(value);
  } catch {
    return value;
  }
}

function defaultAliasFile(): string {
  return path.join(
    process.env.XDG_STATE_HOME || path.join(os.homedir(), ".local", "state"),
    "oar-acp",
    "session-aliases.json",
  );
}

function readSessionAliases(filePath: string): Record<string, string> {
  try {
    const parsed = JSON.parse(readFileSync(filePath, "utf8")) as unknown;
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
    const aliases: Record<string, string> = {};
    for (const [key, value] of Object.entries(parsed as RecordValue)) {
      if (typeof value === "string") aliases[key] = value;
    }
    return aliases;
  } catch {
    return {};
  }
}

function writeSessionAlias(filePath: string, acpSessionId: string, nativeSessionId: string): void {
  const aliases = readSessionAliases(filePath);
  if (aliases[acpSessionId] === nativeSessionId) return;
  aliases[acpSessionId] = nativeSessionId;
  mkdirSync(path.dirname(filePath), { recursive: true });
  const tmpPath = `${filePath}.${process.pid}.${randomUUID()}.tmp`;
  writeFileSync(tmpPath, JSON.stringify(aliases, null, 2), "utf8");
  renameSync(tmpPath, filePath);
}

function installationMessage(snapshot: InstallationSnapshot | undefined): string {
  if (!snapshot || snapshot.kind === "not_found") return "The OAR runtime is not installed";
  return "reason" in snapshot ? snapshot.reason : "The OAR runtime is unsupported";
}

class ProtocolError extends Error {
  constructor(
    readonly code: number,
    message: string,
  ) {
    super(message);
  }
}

export type { JsonRpcId };
