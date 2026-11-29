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

export interface Plugin {
  webhook?(request: WebhookRequest): WebhookResult | Promise<WebhookResult>;
  poll?(request: PollRequest): PollResult | Promise<PollResult>;
}

declare global {
  var dexPlugin: Plugin;
  const dex: {
    hmacSha256(input: { key: string; base64: string }): Promise<string>;
    sha256(input: { base64: string }): Promise<string>;
    timingSafeEqual(input: { a: string; b: string }): Promise<boolean>;
    log(input: { message: string }): Promise<boolean>;
    /** Only in a poll, and only for the origins in the manifest. It follows no redirect. */
    fetch(input: FetchRequest): Promise<FetchResponse>;
  };
}
