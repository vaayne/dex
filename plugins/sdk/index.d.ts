export type Config = Record<string, unknown>;

/** A handle that is valid for this handler call. */
export type Credential = string;

export interface ModuleConfig {
  schema: Config;
  secrets: string[];
}

export interface Manifest {
  apiVersion: 2;
  name: string;
  version: string;
  sources?: SourceModule;
  tools?: ToolModule;
}

export interface SourceModule {
  config: ModuleConfig;
  fetch?: { origins: string[] };
  webhook?: { maxBody: number };
  /** Dex polls each Source at least 60 seconds apart. */
  poll?: { intervalSeconds: number };
}

export interface ToolModule {
  config: ModuleConfig;
  fetch?: { origins: { origin: string; methods: FetchMethod[] }[] };
  /** Each package can declare up to 16 tools. */
  definitions: ToolDefinition[];
}

export interface ToolDefinition {
  name: string;
  description: string;
  parameters: Config;
}

interface HandlerRequest {
  config: Config;
  /** Handles for the configured credentials of this module. */
  credentials: Record<string, Credential | undefined>;
}

export interface WebhookRequest extends HandlerRequest {
  method: string;
  /** Header names are lowercase. Values keep their order in the request. */
  headers: Record<string, string[] | undefined>;
  /** UTF-8 body, or null if the body is not valid UTF-8. */
  body: string | null;
  /** Exact request bytes in standard Base64. */
  bodyBase64: string;
}

export interface SourceEvent {
  type: string;
  /** Stable across webhook and poll for the same upstream change. */
  changeKey: string;
  objects: { type: string; key: string }[];
  revision?: string;
  occurredAt: string;
  /** Up to 200 characters. */
  title?: string;
  /** An HTTPS URL up to 2048 bytes. */
  url?: string;
  /** Plain text, up to 2000 characters. */
  summary?: string;
  /** Upstream author metadata. Host rules determine Monitor eligibility. */
  author?: { login: string; association: string };
}

export interface WebhookResult {
  response: { status: number; body?: string };
  /** Stable across retries of the same upstream delivery. */
  receiptKey?: string;
  /** Only a 2xx response can carry events, up to 100. */
  events: SourceEvent[];
}

export interface PollRequest<Cursor = unknown> extends HandlerRequest {
  /** The cursor from the last committed page, or null on the first poll. */
  cursor: Cursor | null;
}

export interface PollResult<Cursor = unknown> {
  /** Up to 100 events. Dex commits the page and cursor together. */
  events: SourceEvent[];
  /** Omit to keep the cursor. */
  cursor?: Cursor | null;
  /** Ask Dex to run the next page without waiting for the poll interval. */
  again?: boolean;
}

export type FetchMethod = "GET" | "HEAD" | "POST" | "PUT" | "PATCH" | "DELETE";

export interface FetchRequest {
  url: string;
  method: FetchMethod;
  credential?: Credential;
  headers?: Record<string, string>;
  body?: string;
}

export interface FetchResponse {
  status: number;
  /** Header names are lowercase. */
  headers: Record<string, string[] | undefined>;
  body: string;
}

export interface FeedItem {
  /** Stable across fetches. The host supplies a 64-character hexadecimal key. */
  key: string;
  title?: string;
  url?: string;
  summary?: string;
  occurredAt?: string;
}

export interface ToolRequest<Args = Config> extends HandlerRequest {
  args: Args;
  /** Stable for one native tool call. Use it if the upstream supports idempotency keys. */
  operationKey: string;
}

export interface ToolResult {
  /** Up to 64 KiB of text. */
  content: string;
  isError?: boolean;
}

export interface Plugin {
  webhook?(request: WebhookRequest): WebhookResult | Promise<WebhookResult>;
  poll?(request: PollRequest): PollResult | Promise<PollResult>;
  tools?: Record<string, (request: ToolRequest<any>) => ToolResult | Promise<ToolResult>>;
}

declare global {
  var dexPlugin: Plugin;
  const dex: {
    /** Webhook only. The signature has the format sha256=<hex>. */
    verifyHmac(input: { credential: Credential; base64: string; signature: string }): Promise<boolean>;
    /** For polls or tools, within the module's network permissions. */
    fetch(input: FetchRequest): Promise<FetchResponse>;
    /** RSS and Atom entries with plain-text titles and summaries. Up to 900 entries. */
    parseFeed(input: { body: string; url: string }): Promise<FeedItem[]>;
  };
}
