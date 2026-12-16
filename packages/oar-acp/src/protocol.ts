import { createInterface } from "node:readline";

export type JsonRpcId = string | number | null;

export interface JsonRpcRequest {
  readonly jsonrpc: "2.0";
  readonly id: JsonRpcId;
  readonly method: string;
  readonly params?: unknown;
}

export interface JsonRpcNotification {
  readonly jsonrpc: "2.0";
  readonly method: string;
  readonly params?: unknown;
}

export interface JsonRpcSuccessResponse {
  readonly jsonrpc: "2.0";
  readonly id: JsonRpcId;
  readonly result: unknown;
}

export interface JsonRpcErrorDetail {
  readonly code: number;
  readonly message: string;
  readonly data?: unknown;
}

export interface JsonRpcError {
  readonly jsonrpc: "2.0";
  readonly id: JsonRpcId;
  readonly error: JsonRpcErrorDetail;
}

export type JsonRpcResponse = JsonRpcSuccessResponse | JsonRpcError;
export type JsonRpcInbound = JsonRpcRequest | JsonRpcNotification;
export type JsonRpcOutbound = JsonRpcResponse | JsonRpcNotification;

export const JsonRpcErrorCode = {
  ParseError: -32700,
  InvalidRequest: -32600,
  MethodNotFound: -32601,
  InvalidParams: -32602,
  InternalError: -32603,
} as const;

export function writeMessage(
  message: JsonRpcOutbound,
  output: NodeJS.WritableStream = process.stdout,
): void {
  output.write(`${JSON.stringify(message)}\n`);
}

export function writeError(
  id: JsonRpcId,
  code: number,
  message: string,
  data?: unknown,
  output: NodeJS.WritableStream = process.stdout,
): void {
  const error: JsonRpcErrorDetail = {
    code,
    message,
    ...(data === undefined ? {} : { data }),
  };
  writeMessage({ jsonrpc: "2.0", id, error }, output);
}

export interface StdioServerOptions {
  readonly input?: NodeJS.ReadableStream;
  readonly output?: NodeJS.WritableStream;
  readonly onMessage: (message: JsonRpcInbound, server: StdioServer) => void | Promise<void>;
  readonly onClose?: () => void | Promise<void>;
  readonly onError?: (error: unknown) => void;
}

export interface StdioServer {
  readonly output: NodeJS.WritableStream;
  readonly closed: Promise<void>;
  close(): Promise<void>;
  write(message: JsonRpcOutbound): void;
  writeError(id: JsonRpcId, code: number, message: string, data?: unknown): void;
}

export function createStdioServer(options: StdioServerOptions): StdioServer {
  const input = options.input ?? process.stdin;
  const output = options.output ?? process.stdout;
  const lines = createInterface({ input, crlfDelay: Infinity });

  let resolveClosed: () => void = () => {};
  const closed = new Promise<void>((resolve) => {
    resolveClosed = resolve;
  });

  const write = (message: JsonRpcOutbound): void => writeMessage(message, output);
  const error = (id: JsonRpcId, code: number, message: string, data?: unknown): void =>
    writeError(id, code, message, data, output);

  let closing: Promise<void> | undefined;
  const finish = (): Promise<void> => {
    closing ??= (async () => {
      try {
        await options.onClose?.();
      } catch (err) {
        options.onError?.(err);
      } finally {
        resolveClosed();
      }
    })();
    return closing;
  };

  const server: StdioServer = {
    output,
    closed,
    close() {
      lines.close();
      return finish();
    },
    write,
    writeError: error,
  };

  lines.on("close", () => {
    void finish();
  });

  lines.on("line", (line) => {
    const trimmed = line.trim();
    if (trimmed === "") {
      return;
    }
    let parsed: unknown;
    try {
      parsed = JSON.parse(trimmed);
    } catch {
      error(null, JsonRpcErrorCode.ParseError, "Parse error");
      return;
    }
    const message = parseMessage(parsed);
    if (message === null) {
      const id =
        isRecord(parsed) && Object.hasOwn(parsed, "id") && isValidId(parsed.id) ? parsed.id : null;
      error(id, JsonRpcErrorCode.InvalidRequest, "Invalid Request");
      return;
    }
    void Promise.resolve()
      .then(() => options.onMessage(message, server))
      .catch((err: unknown) => {
        options.onError?.(err);
        if ("id" in message) {
          error(message.id, JsonRpcErrorCode.InternalError, "Internal error");
        }
      });
  });

  return server;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isValidId(value: unknown): value is JsonRpcId {
  return value === null || typeof value === "string" || typeof value === "number";
}

function parseMessage(value: unknown): JsonRpcInbound | null {
  if (!isRecord(value) || value.jsonrpc !== "2.0" || typeof value.method !== "string") {
    return null;
  }
  const params = value.params === undefined ? {} : { params: value.params };
  if (Object.hasOwn(value, "id")) {
    if (!isValidId(value.id)) {
      return null;
    }
    return { jsonrpc: "2.0", id: value.id, method: value.method, ...params };
  }
  return { jsonrpc: "2.0", method: value.method, ...params };
}
