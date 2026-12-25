// Local declarations for the Dex plugin runtime. The host injects `dex` and
// `definePlugin`; this file only gives the package TypeScript types.

export type Config = Record<string, unknown>;

export interface ToolResult {
  content: string;
  isError?: boolean;
}

export interface EventDelivery {
  type: string;
  changeKey: string;
  objects: { type: string; key: string }[];
  revision?: string;
  occurredAt: string;
  title?: string;
  url?: string;
  summary?: string;
  author?: { login: string; association: string };
}

export interface PollRequest<Cursor = unknown> {
  config: Config;
  credentials: Record<string, string | undefined>;
  cursor: Cursor | null;
}

export interface PollResult<Cursor = unknown> {
  events: EventDelivery[];
  cursor?: Cursor | null;
  again?: boolean;
}

export interface ToolRequest<Args = Config> {
  args: Args;
  config: Config;
  credentials: Record<string, string | undefined>;
  operationKey: string;
}

export interface FetchResponse {
  status: number;
  headers: Record<string, string[] | undefined>;
  body: string;
}

export interface DexRuntime {
  fetch(input: {
    url: string;
    method?: string;
    credential?: string;
    headers?: Record<string, string>;
    timeoutMs?: number;
  }): Promise<FetchResponse>;
  fs: {
    readText(path: string): Promise<string>;
    writeText(path: string, text: string): Promise<null>;
    readBytes(path: string): Promise<string>;
    writeBytes(path: string, base64: string): Promise<null>;
    list(path?: string): Promise<{ path: string; size: number; updatedAt: string; isDir: boolean }[]>;
    stat(path: string): Promise<{ path: string; size: number; updatedAt: string; isDir: boolean }>;
    mkdir(path: string): Promise<null>;
    remove(path: string, options?: { recursive?: boolean }): Promise<null>;
  };
  crypto: {
    hash(algo: "sha1" | "sha256" | "sha512", data: string): Promise<string>;
    randomUUID(): Promise<string>;
  };
  log: Record<"info" | "warn" | "error", (message: string, fields?: Config) => Promise<boolean>>;
}

declare global {
  const dex: DexRuntime;
  function definePlugin(declaration: unknown): unknown;
}
