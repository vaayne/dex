import type { SourceEvent, WebhookRequest, WebhookResult } from "../../sdk";

type Payload = Omit<SourceEvent, "author">;

const reject = (status: number, body: string): WebhookResult => ({ response: { status, body }, events: [] });
const validKey = (value: unknown): value is string =>
  typeof value === "string" && value.length > 0 && value.length <= 512 && value.trim() === value;

function parse(body: string | null, receiptKey: string): Payload | undefined {
  if (body === null) return;
  try {
    const data: Payload = JSON.parse(body);
    if (!data || !validKey(data.type) || /[*?\[\]]/.test(data.type) || !Array.isArray(data.objects) || !data.objects.length || data.objects.length > 16) return;
    if (data.objects.some((object) => !object || !validKey(object.type) || !validKey(object.key))) return;
    if (typeof data.occurredAt !== "string" || !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:\d{2})$/.test(data.occurredAt)) return;
    const timestamp = Date.parse(data.occurredAt.replace(",", "."));
    if (!Number.isFinite(timestamp) || timestamp < 1) return;
    if (data.changeKey != null && data.changeKey !== "" && !validKey(data.changeKey)) return;
    if (data.revision != null && (typeof data.revision !== "string" || data.revision.length > 512)) return;
    if (data.title != null && (typeof data.title !== "string" || [...data.title.trim()].length > 200)) return;
    if (data.summary != null && (typeof data.summary !== "string" || [...data.summary].length > 2000)) return;
    if (data.url != null && data.url !== "" && (typeof data.url !== "string" || !data.url.startsWith("https://"))) return;
    return {
      type: data.type,
      occurredAt: data.occurredAt,
      objects: data.objects.map(({ type, key }) => ({ type, key })),
      changeKey: data.changeKey || receiptKey,
      revision: data.revision ?? undefined,
      title: data.title ?? undefined,
      summary: data.summary ?? undefined,
      url: data.url ?? undefined,
    };
  } catch {
    return;
  }
}

async function webhook(request: WebhookRequest): Promise<WebhookResult> {
  const delivery = request.headers["x-dex-delivery"]?.[0];
  if (!validKey(delivery)) return reject(400, "invalid delivery");
  const credential = request.credentials.webhookSecret;
  const signature = request.headers["x-dex-signature"]?.[0];
  if (!credential || !signature || !/^sha256=[0-9a-fA-F]{64}$/.test(signature)) return reject(401, "invalid signature");
  if (!(await dex.verifyHmac({ credential, base64: request.bodyBase64, signature }))) {
    return reject(401, "invalid signature");
  }
  const receiptKey = `delivery:${delivery}`;
  if (!validKey(receiptKey)) return reject(400, "invalid delivery");
  const payload = parse(request.body, receiptKey);
  if (!payload) return reject(400, "invalid delivery");
  return { response: { status: 204 }, receiptKey, events: [payload] };
}

export default definePlugin({
  "apiVersion": 2,
  "name": "webhook",
  "version": "2.0.0",
  "sources": {
    "config": {
      "schema": {
        "type": "object",
        "additionalProperties": false
      },
      "secrets": [
        "webhookSecret"
      ]
    },
    "webhook": {
      "maxBody": 1048576
    }
  },
  handlers: { webhook }
});
