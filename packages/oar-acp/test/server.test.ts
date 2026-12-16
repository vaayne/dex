import { describe, expect, test } from "bun:test";
import { mkdtempSync, rmSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import { PassThrough } from "node:stream";
import {
  SessionNotFoundError,
  type Event,
  type InstallationSnapshot,
  type ModelEntry,
  type RefusedSessionOptions,
  type Runtime,
  type Session,
  type SessionOptions,
} from "@botiverse/oar";
import { createOarServer } from "../src/server.js";

type Listener = (event: Event) => void;

interface FakeSessionController {
  readonly session: Session;
  readonly emit: (event: Event) => void;
  readonly prompts: string[];
  abortCount: number;
  disposeCount: number;
}

function createFakeSession(
  id: string,
  onPrompt?: (text: string, ctrl: FakeSessionController) => void,
): FakeSessionController {
  const listeners = new Set<Listener>();
  const prompts: string[] = [];

  const ctrl: FakeSessionController = {
    prompts,
    abortCount: 0,
    disposeCount: 0,
    emit(event: Event) {
      for (const listener of [...listeners]) {
        listener(event);
      }
    },
    session: {
      id,
      events(listener: Listener) {
        listeners.add(listener);
        return () => {
          listeners.delete(listener);
        };
      },
      async prompt(text: string) {
        prompts.push(text);
        onPrompt?.(text, ctrl);
        return { kind: "accepted" } as const;
      },
      async abort() {
        ctrl.abortCount += 1;
      },
      async dispose() {
        ctrl.disposeCount += 1;
      },
    } as unknown as Session,
  };

  return ctrl;
}

interface FakeRuntimeHarnessOptions {
  readonly runtimeId?: string;
  readonly models?: readonly ModelEntry[];
  readonly mcpTransports?: readonly ("stdio" | "http")[];
  readonly refusedSessionOptions?: RefusedSessionOptions;
  readonly onSession?: (options: SessionOptions) => Promise<Session> | Session;
  readonly aliasFile?: string;
}

function createServerHarness(opts: FakeRuntimeHarnessOptions = {}) {
  const ownAliasDir = opts.aliasFile ? undefined : mkdtempSync(path.join(os.tmpdir(), "oar-acp-test-"));
  const aliasFile = opts.aliasFile ?? path.join(ownAliasDir!, "session-aliases.json");
  const input = new PassThrough();
  const output = new PassThrough();
  const messages: Record<string, unknown>[] = [];
  const errors: unknown[] = [];
  const sessionCalls: SessionOptions[] = [];
  let buffer = "";

  output.on("data", (chunk: Buffer | string) => {
    buffer += chunk.toString();
    let idx = buffer.indexOf("\n");
    while (idx !== -1) {
      const line = buffer.slice(0, idx).trim();
      buffer = buffer.slice(idx + 1);
      if (line) {
        messages.push(JSON.parse(line) as Record<string, unknown>);
      }
      idx = buffer.indexOf("\n");
    }
  });

  const installation: Extract<InstallationSnapshot, { kind: "available" }> = {
    kind: "available",
    executable: "/usr/local/bin/fake-cli",
    version: "1.0.0",
  } as Extract<InstallationSnapshot, { kind: "available" }>;

  const runtime = {
    id: opts.runtimeId ?? "test-runtime",
    async installation() {
      return installation;
    },
    async authStatus() {
      return { kind: "logged_in" } as const;
    },
    async listModels() {
      return {
        kind: "ok" as const,
        models: opts.models ?? [
          { id: "model-a", displayName: "Model A", default: true, effortLevels: ["low", "high"] },
          { id: "model-b", displayName: "Model B", effortLevels: ["medium"] },
          { id: "model-disabled", displayName: "Disabled", disabled: true },
        ],
      };
    },
    async session(_inst: unknown, sessionOpts: SessionOptions) {
      sessionCalls.push(sessionOpts);
      if (opts.onSession) {
        return opts.onSession(sessionOpts);
      }
      return createFakeSession(`native-${sessionCalls.length}`).session;
    },
  } as unknown as Runtime;

  const adapter = createOarServer(opts.runtimeId ?? "test-runtime", {
    input,
    output,
    resolveRuntime: () => runtime,
    getCapabilities: () =>
      ({
        mcpTransports: opts.mcpTransports ?? ["stdio", "http"],
        refusedSessionOptions: opts.refusedSessionOptions ?? {},
      }) as ReturnType<typeof import("@botiverse/oar").installedSessionCapabilities>,
    onError: (err) => {
      errors.push(err);
    },
    aliasFile,
  });

  if (ownAliasDir) {
    void adapter.server.closed.finally(() => {
      rmSync(ownAliasDir, { recursive: true, force: true });
    });
  }

  let nextId = 1;

  const send = (payload: Record<string, unknown>) => {
    input.write(`${JSON.stringify({ jsonrpc: "2.0", ...payload })}\n`);
  };

  const request = async (method: string, params?: unknown): Promise<Record<string, unknown>> => {
    const id = nextId++;
    send({ id, method, ...(params === undefined ? {} : { params }) });
    const deadline = Date.now() + 2000;
    while (true) {
      const found = messages.find((msg) => msg.id === id);
      if (found) return found;
      if (Date.now() > deadline) {
        throw new Error(`Timed out waiting for response id=${id} (${method})`);
      }
      await new Promise((resolve) => setTimeout(resolve, 10));
    }
  };

  return { input, output, adapter, messages, errors, sessionCalls, send, request };
}

describe("OAR ACP server", () => {
  test("initialize reports dynamic capabilities, hides refused options, and exposes single Full access mode", async () => {
    const harness = createServerHarness({
      mcpTransports: ["stdio", "http"],
      refusedSessionOptions: {
        appendSystemPrompt: "unsupported",
        mcpServers: "unsupported",
      },
    });

    const resp = await harness.request("initialize");
    const result = resp.result as Record<string, unknown>;
    expect(result.protocolVersion).toBe(2);
    expect(result.capabilities).toEqual({
      session: { prompt: {}, resume: {} },
    });

    const configOptions = result.configOptions as Array<Record<string, unknown>>;
    const modelOpt = configOptions.find((o) => o.configId === "model");
    expect(modelOpt).toEqual({
      configId: "model",
      category: "model",
      type: "select",
      currentValue: "model-a",
      options: [
        { value: "model-a", name: "Model A" },
        { value: "model-b", name: "Model B" },
      ],
    });

    const thoughtOpt = configOptions.find((o) => o.configId === "thought_level");
    expect(thoughtOpt).toEqual({
      configId: "thought_level",
      category: "thought_level",
      type: "select",
      options: [
        { value: "low", name: "low" },
        { value: "high", name: "high" },
      ],
    });

    const modeOpt = configOptions.find((o) => o.configId === "mode");
    expect(modeOpt?.currentValue).toBe("full-access");
    expect((modeOpt?.options as Array<Record<string, unknown>>).map((o) => o.value)).toEqual(["full-access"]);
    expect((modeOpt?.options as Array<Record<string, unknown>>)[0]?.name).toBe("Full access");

    const badMode = await harness.request("session/set_mode", { modeId: "ask" });
    expect((badMode.error as Record<string, unknown>).code).toBe(-32602);

    // Refused options must not be forwarded to runtime.session.
    await harness.request("session/new", {
      cwd: "/tmp/project",
      systemPrompt: { mode: "append", content: "extra instructions" },
      mcpServers: [{ name: "dex", type: "http", url: "http://127.0.0.1:9999/mcp" }],
    });
    expect(harness.sessionCalls[0]).toEqual({ cwd: "/tmp/project" });

    harness.input.end();
    await harness.adapter.server.closed;
  });

  test("session/new forwards allowed options and session/resume emits idle state without replaying history", async () => {
    const first = createFakeSession("sess-1");
    const resumed = createFakeSession("sess-resumed");
    let count = 0;

    const harness = createServerHarness({
      mcpTransports: ["stdio", "http"],
      onSession: (opts) => {
        if (opts.resume === "missing-session") {
          throw new SessionNotFoundError("missing-session");
        }
        count += 1;
        return count === 1 ? first.session : resumed.session;
      },
    });

    const initResp = await harness.request("initialize");
    expect((initResp.result as Record<string, unknown>).capabilities).toEqual({
      session: {
        prompt: {},
        resume: {},
        mcp: { stdio: {}, http: {} },
        systemPrompt: {},
      },
    });

    const created = await harness.request("session/new", {
      cwd: "/tmp/work",
      model: "model-b",
      effort: "medium",
      systemPrompt: { mode: "append", content: [{ type: "text", text: "append-me" }] },
      mcpServers: [
        { name: "dex", type: "http", url: "http://127.0.0.1:8787/mcp", headers: [{ name: "Authorization", value: "Bearer t" }] },
        { name: "local", command: "node", args: ["server.js"], env: { KEY: "VAL" } },
      ],
    });
    expect((created.result as Record<string, unknown>).sessionId).toBe("sess-1");
    expect(harness.sessionCalls[0]).toEqual({
      cwd: "/tmp/work",
      model: "model-b",
      effort: "medium",
      appendSystemPrompt: "append-me",
      mcpServers: [
        { name: "dex", type: "http", url: "http://127.0.0.1:8787/mcp", headers: { Authorization: "Bearer t" } },
        { name: "local", command: "node", args: ["server.js"], env: { KEY: "VAL" } },
      ],
    });

    const beforeResumeCount = harness.messages.length;
    const resumeResp = await harness.request("session/resume", {
      sessionId: "external-42",
      cwd: "/tmp/work",
    });
    expect((resumeResp.result as Record<string, unknown>).sessionId).toBe("external-42");

    // Verify state_update: idle was emitted right before the resume response, with no history replay.
    const resumeSlice = harness.messages.slice(beforeResumeCount);
    expect(resumeSlice).toHaveLength(2);
    expect(resumeSlice[0]).toEqual({
      jsonrpc: "2.0",
      method: "session/update",
      params: {
        sessionId: "external-42",
        update: { sessionUpdate: "state_update", state: "idle" },
      },
    });
    expect(resumeSlice[1]?.id).toBe(resumeResp.id);

    const notFound = await harness.request("session/resume", {
      sessionId: "missing-session",
      cwd: "/tmp/work",
    });
    expect((notFound.error as Record<string, unknown>).code).toBe(-32002);

    harness.input.end();
    await harness.adapter.server.closed;
  });

  test("session/prompt projects text_delta, reasoning, tool_call lifecycle, and turn_ended", async () => {
    const fake = createFakeSession("sess-stream", (_text, ctrl) => {
      queueMicrotask(() => {
        ctrl.emit({ kind: "reasoning", sessionId: "sess-stream", messageId: "t1", content: { kind: "text", text: "thinking..." } } as Event);
        ctrl.emit({ kind: "text_delta", sessionId: "sess-stream", messageId: "m1", text: "Hello " } as Event);
        ctrl.emit({
          kind: "tool_call_started",
          sessionId: "sess-stream",
          callId: "call-1",
          tool: "bash",
          toolName: "shell",
          input: '{"cmd":"ls"}',
        } as Event);
        ctrl.emit({
          kind: "tool_call_input",
          sessionId: "sess-stream",
          callId: "call-1",
          input: '{"cmd":"ls -la"}',
        } as Event);
        ctrl.emit({
          kind: "tool_call_progress",
          sessionId: "sess-stream",
          callId: "call-1",
          output: "file1",
          outputDelta: "\nfile2",
        } as Event);
        ctrl.emit({
          kind: "tool_call_ended",
          sessionId: "sess-stream",
          callId: "call-1",
          result: "completed",
          content: [
            { type: "text", text: "done" },
            { type: "other", value: { ok: true } },
          ],
        } as Event);
        ctrl.emit({ kind: "turn_ended", sessionId: "sess-stream", outcome: { kind: "completed" } } as Event);
      });
    });

    const harness = createServerHarness({ onSession: () => fake.session });
    await harness.request("initialize");
    await harness.request("session/new", { cwd: "/tmp/work" });

    const before = harness.messages.length;
    const promptResp = await harness.request("session/prompt", {
      sessionId: "sess-stream",
      prompt: [{ type: "text", text: "run ls" }],
    });

    expect((promptResp.result as Record<string, unknown>).stopReason).toBe("end_turn");
    expect(fake.prompts).toEqual(["run ls"]);

    const updates = harness.messages
      .slice(before)
      .filter((m) => m.method === "session/update")
      .map((m) => (m.params as Record<string, unknown>).update);

    expect(updates).toEqual([
      { sessionUpdate: "state_update", state: "running" },
      { sessionUpdate: "agent_thought_chunk", messageId: "t1", content: { type: "text", text: "thinking..." } },
      { sessionUpdate: "agent_message_chunk", messageId: "m1", content: { type: "text", text: "Hello " } },
      {
        sessionUpdate: "tool_call",
        toolCallId: "call-1",
        title: "bash",
        name: "shell",
        kind: "other",
        status: "in_progress",
        rawInput: { cmd: "ls" },
      },
      { sessionUpdate: "tool_call_update", toolCallId: "call-1", rawInput: { cmd: "ls -la" } },
      {
        sessionUpdate: "tool_call_update",
        toolCallId: "call-1",
        content: [{ type: "content", content: { type: "text", text: "file1" } }],
      },
      {
        sessionUpdate: "tool_call_content_chunk",
        toolCallId: "call-1",
        content: { type: "content", content: { type: "text", text: "\nfile2" } },
      },
      {
        sessionUpdate: "tool_call_update",
        toolCallId: "call-1",
        status: "completed",
        content: [
          { type: "content", content: { type: "text", text: "done" } },
          { type: "content", content: { type: "text", text: '{"ok":true}' } },
        ],
      },
      { sessionUpdate: "state_update", state: "idle", stopReason: "end_turn" },
    ]);

    harness.input.end();
    await harness.adapter.server.closed;
  });

  test("session/cancel notification without id aborts turn without sending a response", async () => {
    const fake = createFakeSession("sess-cancel");
    fake.session.abort = async () => {
      fake.abortCount += 1;
      fake.emit({ kind: "turn_ended", sessionId: "sess-cancel", outcome: { kind: "aborted" } } as Event);
    };

    const harness = createServerHarness({ onSession: () => fake.session });
    await harness.request("initialize");
    await harness.request("session/new", { cwd: "/tmp/work" });

    const promptPromise = harness.request("session/prompt", {
      sessionId: "sess-cancel",
      prompt: "long running task",
    });

    // Wait briefly for prompt to subscribe, then send cancel notification without id.
    await new Promise((resolve) => setTimeout(resolve, 20));
    harness.send({ method: "session/cancel", params: { sessionId: "sess-cancel" } });

    const promptResp = await promptPromise;
    expect(fake.abortCount).toBe(1);
    expect((promptResp.result as Record<string, unknown>).stopReason).toBe("cancelled");
    expect(harness.messages.filter((m) => m.id === null)).toHaveLength(0);

    harness.input.end();
    await harness.adapter.server.closed;
  });

  test("session/set_config_option omits resume before first prompt, passes resume after prompt, preserves sessionId, and EOF disposes sessions", async () => {
    const original = createFakeSession("native-orig");
    const reopenedBeforePrompt = createFakeSession("native-reopened-1", (_text, ctrl) => {
      queueMicrotask(() => {
        ctrl.emit({ kind: "text_delta", sessionId: "native-reopened-1", messageId: "m2", text: "after switch" } as Event);
        ctrl.emit({ kind: "turn_ended", sessionId: "native-reopened-1", outcome: { kind: "completed" } } as Event);
      });
    });
    const reopenedAfterPrompt = createFakeSession("native-reopened-2", (_text, ctrl) => {
      queueMicrotask(() => {
        ctrl.emit({ kind: "text_delta", sessionId: "native-reopened-2", messageId: "m3", text: "after second switch" } as Event);
        ctrl.emit({ kind: "turn_ended", sessionId: "native-reopened-2", outcome: { kind: "completed" } } as Event);
      });
    });
    let call = 0;

    const harness = createServerHarness({
      onSession: () => {
        call += 1;
        if (call === 1) return original.session;
        if (call === 2) return reopenedBeforePrompt.session;
        return reopenedAfterPrompt.session;
      },
    });

    await harness.request("initialize");
    const created = await harness.request("session/new", { cwd: "/tmp/work" });
    expect((created.result as Record<string, unknown>).sessionId).toBe("native-orig");

    // Before first prompt: must reopen without resume.
    const updatedBefore = await harness.request("session/set_config_option", {
      sessionId: "native-orig",
      configId: "model",
      value: "model-b",
    });
    expect(updatedBefore.error).toBeUndefined();
    expect(original.disposeCount).toBe(1);
    expect(harness.sessionCalls[1]?.resume).toBeUndefined();
    expect(harness.sessionCalls[1]?.model).toBe("model-b");

    const beforePrompt = harness.messages.length;
    const promptResp = await harness.request("session/prompt", {
      sessionId: "native-orig",
      prompt: "hello again",
    });
    expect((promptResp.result as Record<string, unknown>).stopReason).toBe("end_turn");

    // Updates must still carry the original external sessionId.
    const textUpdate = harness.messages
      .slice(beforePrompt)
      .find(
        (m) =>
          m.method === "session/update" &&
          ((m.params as Record<string, unknown>).update as Record<string, unknown>).sessionUpdate ===
            "agent_message_chunk",
      );
    expect((textUpdate?.params as Record<string, unknown>)?.sessionId).toBe("native-orig");

    // After first prompt: must reopen with resume pointing to the active native session ID.
    const updatedAfter = await harness.request("session/set_config_option", {
      sessionId: "native-orig",
      configId: "thought_level",
      value: "medium",
    });
    expect(updatedAfter.error).toBeUndefined();
    expect(reopenedBeforePrompt.disposeCount).toBe(1);
    expect(harness.sessionCalls[2]?.resume).toBe("native-reopened-1");
    expect(harness.sessionCalls[2]?.model).toBe("model-b");
    expect(harness.sessionCalls[2]?.effort).toBe("medium");

    const secondPromptResp = await harness.request("session/prompt", {
      sessionId: "native-orig",
      prompt: "after effort switch",
    });
    expect((secondPromptResp.result as Record<string, unknown>).stopReason).toBe("end_turn");

    // Closing stdin must dispose active sessions.
    harness.input.end();
    await harness.adapter.server.closed;
    expect(reopenedAfterPrompt.disposeCount).toBe(1);
  });

  test("session/set_config_option passes resume immediately on resumed sessions", async () => {
    const resumed = createFakeSession("native-resumed");
    const reopened = createFakeSession("native-resumed-2");
    let call = 0;

    const harness = createServerHarness({
      onSession: () => {
        call += 1;
        return call === 1 ? resumed.session : reopened.session;
      },
    });

    await harness.request("initialize");
    const res = await harness.request("session/resume", {
      sessionId: "external-99",
      cwd: "/tmp/work",
    });
    expect((res.result as Record<string, unknown>).sessionId).toBe("external-99");

    const updated = await harness.request("session/set_config_option", {
      sessionId: "external-99",
      configId: "model",
      value: "model-b",
    });
    expect(updated.error).toBeUndefined();
    expect(harness.sessionCalls[1]?.resume).toBe("native-resumed");
    expect(harness.sessionCalls[1]?.model).toBe("model-b");

    harness.input.end();
    await harness.adapter.server.closed;
    expect(reopened.disposeCount).toBe(1);
  });

  test("session/resume across server instances resolves persisted acpSessionId alias while preserving external sessionId", async () => {
    const aliasDir = mkdtempSync(path.join(os.tmpdir(), "oar-acp-alias-"));
    const aliasFile = path.join(aliasDir, "nested", "session-aliases.json");

    try {
      const s1 = createFakeSession("s1");
      const s2 = createFakeSession("s2");
      let firstCall = 0;

      const instance1 = createServerHarness({
        aliasFile,
        onSession: () => {
          firstCall += 1;
          return firstCall === 1 ? s1.session : s2.session;
        },
      });

      await instance1.request("initialize");
      const created = await instance1.request("session/new", { cwd: "/tmp/work" });
      expect((created.result as Record<string, unknown>).sessionId).toBe("s1");

      const updated = await instance1.request("session/set_config_option", {
        sessionId: "s1",
        configId: "model",
        value: "model-b",
      });
      expect(updated.error).toBeUndefined();

      instance1.input.end();
      await instance1.adapter.server.closed;

      const resumedSession = createFakeSession("s2");
      const instance2 = createServerHarness({
        aliasFile,
        onSession: () => resumedSession.session,
      });

      await instance2.request("initialize");
      const beforeResume = instance2.messages.length;
      const resumed = await instance2.request("session/resume", {
        sessionId: "s1",
        cwd: "/tmp/work",
      });

      expect(instance2.sessionCalls[0]?.resume).toBe("s2");
      expect((resumed.result as Record<string, unknown>).sessionId).toBe("s1");

      const resumeSlice = instance2.messages.slice(beforeResume);
      expect(resumeSlice).toHaveLength(2);
      expect(resumeSlice[0]).toEqual({
        jsonrpc: "2.0",
        method: "session/update",
        params: {
          sessionId: "s1",
          update: { sessionUpdate: "state_update", state: "idle" },
        },
      });
      expect(resumeSlice[1]?.id).toBe(resumed.id);

      instance2.input.end();
      await instance2.adapter.server.closed;
    } finally {
      rmSync(aliasDir, { recursive: true, force: true });
    }
  });
});
