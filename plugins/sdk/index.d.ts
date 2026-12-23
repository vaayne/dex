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
  fetch?: FetchPermission[] | { origins: string[]; allowPrivateNetwork?: boolean };
  allowPrivateNetwork?: boolean;
  artifacts?: { write: boolean };
  webhook?: { maxBody: number };
  /** Dex polls each Source at least 60 seconds apart. */
  poll?: { intervalSeconds: number };
}

export interface ToolModule {
  config: ModuleConfig;
  fetch?: FetchPermission[] | { origins: FetchPermission[]; allowPrivateNetwork?: boolean };
  allowPrivateNetwork?: boolean;
  artifacts?: { write: boolean };
  /** Each package can declare up to 16 tools. */
  definitions: ToolDefinition[];
}

export interface ToolDefinition {
  name: string;
  description: string;
  parameters: Config;
  approval?: "always";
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
  artifacts?: { id: string; version: number; title: string }[];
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

export interface FetchPermission { origin: string; methods: FetchMethod[] }

export type FetchMethod = "GET" | "HEAD" | "POST" | "PUT" | "PATCH" | "DELETE";

export interface FetchRequest {
  url: string;
  method?: FetchMethod;
  /** Bearer authentication. Do not combine with auth. */
  credential?: Credential;
  auth?:
    | { type: "bearer"; credential: Credential }
    | { type: "header" | "query"; name: string; credential: Credential }
    | { type: "basic"; username: string; credential: Credential };
  headers?: Record<string, string>;
  /** Supply at most one body format. */
  body?: string;
  json?: unknown;
  form?: Record<string, string>;
  bodyBase64?: string;
  timeoutMs?: number;
  followRedirects?: boolean;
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
  content?: string;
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

export interface PluginDeclaration extends Manifest {
  handlers: Plugin;
}

export type HashAlgorithm = "sha1" | "sha256" | "sha512";
export interface FileEntry {
  path: string;
  size: number;
  updatedAt: string;
  isDir: boolean;
}

export interface KeyEntry {
  key: string;
  size: number;
  updatedAt: string;
  expiresAt?: string;
}

declare global {
  function definePlugin(declaration: PluginDeclaration): PluginDeclaration;
  const dex: {
    artifacts: {
      /** Up to 10 MiB. Requires the module's approved Artifact write permission. */
      publish(input: {
        title: string;
        filename: string;
        contentType?: string;
        artifactId?: string;
      } & ({ content: string; contentBase64?: never } | { content?: never; contentBase64: string })):
        Promise<{ id: string; version: number; url: string }>;
    };
    fs: {
      readText(path: string): Promise<string>;
      writeText(path: string, text: string): Promise<null>;
      /** Binary file contents use standard Base64. */
      readBytes(path: string): Promise<string>;
      writeBytes(path: string, base64: string): Promise<null>;
      list(path?: string): Promise<FileEntry[]>;
      stat(path: string): Promise<FileEntry>;
      mkdir(path: string): Promise<null>;
      remove(path: string, options?: { recursive?: boolean }): Promise<null>;
    };
    kv: {
      /** Missing and expired keys return null. */
      get(key: string): Promise<unknown>;
      set(key: string, value: unknown, options?: { ttlSeconds?: number }): Promise<null>;
      delete(key: string): Promise<null>;
      list(prefix?: string): Promise<KeyEntry[]>;
    };
    crypto: {
      /** Hash and HMAC take UTF-8 text and return lowercase hex. */
      hash(algo: HashAlgorithm, data: string): Promise<string>;
      hmac(algo: HashAlgorithm, key: string | { credential: Credential }, data: string): Promise<string>;
      randomUUID(): Promise<string>;
      /** Request 1 to 65536 bytes. The result uses standard Base64. */
      randomBytes(n: number): Promise<string>;
    };
    log: Record<"info" | "warn" | "error", (message: string, fields?: Config) => Promise<boolean>>;
    /** Webhook only. The signature has the format sha256=<hex>. */
    verifyHmac(input: { credential: Credential; base64: string; signature: string }): Promise<boolean>;
    /** For polls or tools, within the module's network permissions. */
    fetch(input: FetchRequest): Promise<FetchResponse>;
    /** RSS and Atom entries with plain-text titles and summaries. Up to 900 entries. */
    parseFeed(input: { body: string; url: string }): Promise<FeedItem[]>;
  };
}
