export type EventRight = "createTask" | "resolveWait";
export type Config = Record<string, unknown>;

export interface Manifest {
  apiVersion: 1;
  name: string;
  version: string;
  config: { schema: Config; secrets: string[] };
  /** HTTPS origins that dex.fetch can reach in a poll, such as "https://api.example.com". */
  fetch?: { origins: string[] };
  /** Declare a webhook, a poll, or both. */
  trigger: {
    webhook?: { maxBody: number };
    /** Dex polls each Source at most once per interval, at least 60 seconds apart. */
    poll?: { intervalSeconds: number };
    objects: string[];
    events: Record<string, { may: EventRight[] }>;
  };
  /** At most 16 tools. A Bot that selects the plugin gets each tool as <plugin>_<name>. */
  tools?: ToolDeclaration[];
  /**
   * The Owner confirms a Hook at install. A task.changed Hook sees the Task changes of all Bots. A
   * toolBefore Hook is a tool policy: it decides the calls of the tools in toolBefore.
   */
  hooks?: ("task.changed" | "toolBefore")[];
  /** Required with the toolBefore Hook. 1 to 32 tool names, such as "bash" or "notes_file". */
  toolBefore?: { tools: string[] };
}

export interface ToolDeclaration {
  /** Lowercase letters, digits, and underscores, up to 32 characters. */
  name: string;
  description: string;
  /** A JSON Schema object. Dex adds the required sourceId argument. */
  parameters: Config;
}

export interface WebhookRequest {
  method: string;
  /** Header names are lowercase. Values keep their order in the request. */
  headers: Record<string, string[] | undefined>;
  /** UTF-8 body, or null if the body is not valid UTF-8. */
  body: string | null;
  /** Exact request bytes in standard Base64. Use this field to verify signatures. */
  bodyBase64: string;
  config: Config;
  secrets: Record<string, string | undefined>;
}

export interface TriggerEvent {
  /** Stable for each delivery or page item, so a replay is a duplicate. */
  id: string;
  type: string;
  /** Shared by the webhook and the poll for the same upstream change. */
  changeKey?: string;
  objects: { type: string; key: string }[];
  revision?: string;
  /** RFC 3339 upstream snapshot time proving revision is this single object's current head. Requires resolveWait. Never use completion or delivery time. */
  headObservedAt?: string;
  title?: string;
  content?: string;
  sourceUrl?: string;
  occurredAt: string;
  /** Upstream author data for the Timeline. It grants no right. */
  author?: { login: string; association: string };
  /** A subset of the rights of the event type, for example [] for an untrusted author. */
  may?: EventRight[];
}

export interface WebhookResult {
  response: { status: number; body?: string };
  /** Only a 2xx response can carry Events, at most 100. */
  events: TriggerEvent[];
}

export interface PollRequest<Cursor = unknown> {
  config: Config;
  secrets: Record<string, string | undefined>;
  /** The cursor that the last committed page returned, or null. */
  cursor: Cursor | null;
}

export interface PollResult<Cursor = unknown> {
  /** At most 100 Events. If one is invalid, Dex commits nothing from this page. */
  events: TriggerEvent[];
  /** Saved with the Events in one transaction. Omit it to keep the cursor. */
  cursor?: Cursor | null;
  /** Run again at once with the new cursor. One run reads at most 10 pages. */
  again?: boolean;
}

export interface FetchRequest {
  url: string;
  method?: "GET" | "HEAD" | "POST" | "PUT" | "PATCH" | "DELETE";
  headers?: Record<string, string>;
  body?: string;
}

export interface FetchResponse {
  status: number;
  /** Header names are lowercase. */
  headers: Record<string, string[] | undefined>;
  body: string;
}

export interface ToolRequest<Args = Record<string, unknown>> {
  tool: string;
  /** The model arguments without sourceId. Dex checked them against the declared schema. */
  args: Args;
  /** The enabled Source of this plugin that the model chose. */
  sourceId: string;
  config: Config;
  secrets: Record<string, string | undefined>;
  /** Stable for one native tool call. Use it as an upstream idempotency key if the upstream has one. */
  operationKey: string;
}

export interface ToolLink {
  taskId: string;
  /** Must be the sourceId of the request. */
  sourceId: string;
  /** A declared object type in the Source namespace. */
  object: { type: string; key: string };
}

export interface ToolResult {
  /** Text for the model, up to 64 KiB. */
  content: string;
  isError?: boolean;
  /** At most 16 links. Dex commits them with the tool receipt. An error result has no links. */
  links?: ToolLink[];
}

/**
 * One committed Task change. From its first enable, Dex calls the Hook at least once for each
 * change, in commit order. A disable pauses the calls, and an enable continues with the changes from
 * the pause.
 * The Hook gets no Source config, no secrets, and no dex.fetch. Dex ignores the result.
 */
export interface HookRequest {
  type: "task.changed";
  /** Increases in commit order. Use it to find a change that Dex gave again. */
  entryId: number;
  config: Config;
  /** The Task when Dex calls the Hook, not when the change was committed. */
  task: { id: string; key: string; title: string; status: string; assigneeBotId: string };
  entry: {
    seq: number;
    kind: string;
    tag: string;
    actorKind: string;
    actorBotId: string;
    trust: string;
    content: string;
    /** Unix milliseconds. */
    createdAt: number;
  };
}

/**
 * One tool call of a Bot after Dex validated its arguments and before it runs. The policy gets no
 * Source config, no secrets, and no dex.fetch, and it cannot write. It must decide within 1 second.
 */
export interface ToolBeforeRequest {
  type: "toolBefore";
  tool: string;
  /** The arguments that the tool gets. */
  arguments: Record<string, unknown>;
  botId: string;
  /** code is a call from a code mode script. */
  caller: "model" | "code";
  config: Config;
}

/**
 * allow lets the call run unless another policy denies or asks. deny stops it. ask stops it and asks
 * the Owner to approve one same call. A reason is up to 500 characters, and the Owner or the model
 * reads it.
 */
export interface ToolBeforeResult {
  decision: "allow" | "deny" | "ask";
  reason?: string;
}

export interface Plugin {
  webhook?(request: WebhookRequest): WebhookResult | Promise<WebhookResult>;
  poll?(request: PollRequest): PollResult | Promise<PollResult>;
  tools?: Record<string, (request: ToolRequest<any>) => ToolResult | Promise<ToolResult>>;
  /** A thrown error or a timeout is a failure. After 10 failures, Dex skips the change. */
  hooks?: {
    "task.changed"?(request: HookRequest): void | Promise<void>;
    /** A thrown error, a timeout, or an invalid result denies the call. */
    toolBefore?(request: ToolBeforeRequest): ToolBeforeResult | Promise<ToolBeforeResult>;
  };
}

declare global {
  var dexPlugin: Plugin;
  const dex: {
    hmacSha256(input: { key: string; base64: string }): Promise<string>;
    sha256(input: { base64: string }): Promise<string>;
    timingSafeEqual(input: { a: string; b: string }): Promise<boolean>;
    log(input: { message: string }): Promise<boolean>;
    /** Only in a poll or a tool, and only for the origins in the manifest. It follows no redirect. */
    fetch(input: FetchRequest): Promise<FetchResponse>;
  };
}
