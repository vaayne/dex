import { describe, expect, test } from "bun:test";
import { PassThrough } from "node:stream";
import {
  createStdioServer,
  JsonRpcErrorCode,
  type JsonRpcInbound,
} from "../src/protocol.js";

function createTestHarness(options?: {
  onMessage?: (message: JsonRpcInbound) => void | Promise<void>;
  onClose?: () => void | Promise<void>;
  onError?: (error: unknown) => void;
}) {
  const input = new PassThrough();
  const output = new PassThrough();
  const lines: Record<string, unknown>[] = [];
  let buffer = "";

  output.on("data", (chunk: Buffer | string) => {
    buffer += chunk.toString();
    let idx = buffer.indexOf("\n");
    while (idx !== -1) {
      const line = buffer.slice(0, idx).trim();
      buffer = buffer.slice(idx + 1);
      if (line) {
        lines.push(JSON.parse(line) as Record<string, unknown>);
      }
      idx = buffer.indexOf("\n");
    }
  });

  const server = createStdioServer({
    input,
    output,
    onMessage: options?.onMessage ?? (() => {}),
    onClose: options?.onClose,
    onError: options?.onError,
  });

  const sendLine = (raw: string) => {
    input.write(`${raw}\n`);
  };

  const waitForMessages = async (count: number, timeoutMs = 1000): Promise<Record<string, unknown>[]> => {
    const deadline = Date.now() + timeoutMs;
    while (lines.length < count) {
      if (Date.now() > deadline) {
        throw new Error(`Timed out waiting for ${count} messages, got ${lines.length}`);
      }
      await new Promise((resolve) => setTimeout(resolve, 10));
    }
    return lines;
  };

  return { input, output, server, lines, sendLine, waitForMessages };
}

describe("protocol createStdioServer", () => {
  test("parses valid requests and notifications while skipping blank lines", async () => {
    const received: JsonRpcInbound[] = [];
    const { input, server, sendLine } = createTestHarness({
      onMessage: (message) => {
        received.push(message);
      },
    });

    sendLine("");
    sendLine("   ");
    sendLine(JSON.stringify({ jsonrpc: "2.0", id: 1, method: "initialize", params: { a: 1 } }));
    sendLine(JSON.stringify({ jsonrpc: "2.0", method: "session/cancel", params: { sessionId: "s1" } }));
    input.end();
    await server.closed;

    expect(received).toEqual([
      { jsonrpc: "2.0", id: 1, method: "initialize", params: { a: 1 } },
      { jsonrpc: "2.0", method: "session/cancel", params: { sessionId: "s1" } },
    ]);
  });

  test("returns ParseError for malformed JSON and InvalidRequest for invalid envelope", async () => {
    const { input, server, sendLine, waitForMessages } = createTestHarness();

    sendLine("{not-json");
    sendLine(JSON.stringify({ jsonrpc: "1.0", id: "req-1", method: "initialize" }));
    sendLine(JSON.stringify({ jsonrpc: "2.0", id: { bad: true }, method: "initialize" }));
    sendLine(JSON.stringify({ jsonrpc: "2.0", id: 42 }));

    const messages = await waitForMessages(4);
    input.end();
    await server.closed;

    expect(messages[0]).toEqual({
      jsonrpc: "2.0",
      id: null,
      error: { code: JsonRpcErrorCode.ParseError, message: "Parse error" },
    });
    expect(messages[1]).toEqual({
      jsonrpc: "2.0",
      id: "req-1",
      error: { code: JsonRpcErrorCode.InvalidRequest, message: "Invalid Request" },
    });
    expect(messages[2]).toEqual({
      jsonrpc: "2.0",
      id: null,
      error: { code: JsonRpcErrorCode.InvalidRequest, message: "Invalid Request" },
    });
    expect(messages[3]).toEqual({
      jsonrpc: "2.0",
      id: 42,
      error: { code: JsonRpcErrorCode.InvalidRequest, message: "Invalid Request" },
    });
  });

  test("reports InternalError for failing requests and stays silent for failing notifications", async () => {
    const errors: unknown[] = [];
    const { input, server, sendLine, waitForMessages } = createTestHarness({
      onMessage: async () => {
        throw new Error("boom");
      },
      onError: (err) => {
        errors.push(err);
      },
    });

    sendLine(JSON.stringify({ jsonrpc: "2.0", method: "notify/fail" }));
    sendLine(JSON.stringify({ jsonrpc: "2.0", id: "req-err", method: "request/fail" }));

    const messages = await waitForMessages(1);
    input.end();
    await server.closed;

    expect(messages).toEqual([
      {
        jsonrpc: "2.0",
        id: "req-err",
        error: { code: JsonRpcErrorCode.InternalError, message: "Internal error" },
      },
    ]);
    expect(errors).toHaveLength(2);
  });

  test("runs onClose once on stdin EOF", async () => {
    let closeCalls = 0;
    const { input, server } = createTestHarness({
      onClose: async () => {
        closeCalls += 1;
      },
    });

    input.end();
    await server.closed;
    await server.close();

    expect(closeCalls).toBe(1);
  });
});
