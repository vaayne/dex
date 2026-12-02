export type EventRight = "createTask" | "resolveWait";
export type Config = Record<string, unknown>;

export interface Manifest {
  apiVersion: 1;
  name: string;
  version: string;
  config: { schema: Config; secrets: string[] };
  trigger: {
    webhook: { maxBody: number };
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
  id: string;
  type: string;
  changeKey?: string;
  objects: { type: string; key: string }[];
  revision?: string;
  title?: string;
  content?: string;
  sourceUrl?: string;
  occurredAt: string;
}

export interface WebhookResult {
  response: { status: number; body?: string };
  events: [] | [TriggerEvent];
}

export interface Plugin {
  webhook(request: WebhookRequest): WebhookResult | Promise<WebhookResult>;
}

declare global {
  var dexPlugin: Plugin;
  const dex: {
    hmacSha256(input: { key: string; base64: string }): Promise<string>;
    sha256(input: { base64: string }): Promise<string>;
    timingSafeEqual(input: { a: string; b: string }): Promise<boolean>;
    log(input: { message: string }): Promise<boolean>;
  };
}
