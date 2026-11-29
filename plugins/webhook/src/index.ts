import type { TriggerEvent, WebhookRequest, WebhookResult } from "../../sdk";

type Payload = Omit<TriggerEvent, "id">;

const reject = (status: number, body: string): WebhookResult => ({ response: { status, body }, events: [] });
const validKey = (value: unknown): value is string =>
  typeof value === "string" && value.length > 0 && value.length <= 512 && value.trim() === value;

function parse(body: string | null): Payload | undefined {
  if (body === null) return;
  try {
    const data: Payload = JSON.parse(body);
    if (!data || !validKey(data.type) || !Array.isArray(data.objects) || !data.objects.length || data.objects.length > 16) return;
    if (data.objects.some((object) => !object || !validKey(object.type) || !validKey(object.key))) return;
    if (typeof data.occurredAt !== "string" || !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:\d{2})$/.test(data.occurredAt)) return;
    if (!Number.isFinite(Date.parse(data.occurredAt.replace(",", "."))) || Date.parse(data.occurredAt.replace(",", ".")) < 1) return;
    if (data.changeKey != null && data.changeKey !== "" && !validKey(data.changeKey)) return;
    if (data.revision != null && (typeof data.revision !== "string" || data.revision.length > 512)) return;
    if (data.title != null && (typeof data.title !== "string" || [...data.title.trim()].length > 160)) return;
    if (data.content != null && (typeof data.content !== "string" || [...data.content].length > 32000)) return;
    if (data.sourceUrl != null && data.sourceUrl !== "" && (typeof data.sourceUrl !== "string" || !data.sourceUrl.startsWith("https://"))) return;
    return {
      type: data.type,
      occurredAt: data.occurredAt,
      objects: data.objects.map(({ type, key }) => ({ type, key })),
      changeKey: data.changeKey ?? undefined,
      revision: data.revision ?? undefined,
      title: data.title ?? undefined,
      content: data.content ?? undefined,
      sourceUrl: data.sourceUrl ?? undefined,
    };
  } catch {
    return;
  }
}

async function webhook(request: WebhookRequest): Promise<WebhookResult> {
  const delivery = request.headers["x-dex-delivery"]?.[0];
  if (!delivery || !validKey(`delivery:${delivery}`)) return reject(400, "invalid delivery");
  const key = request.secrets.webhookSecret;
  const signature = request.headers["x-dex-signature"]?.[0];
  if (!key || !signature || !/^sha256=[0-9a-fA-F]{64}$/.test(signature)) return reject(401, "invalid signature");
  const digest = await dex.hmacSha256({ key, base64: request.bodyBase64 });
  if (!(await dex.timingSafeEqual({ a: digest, b: signature.slice(7).toLowerCase() }))) {
    return reject(401, "invalid signature");
  }
  const payload = parse(request.body);
  if (!payload) return reject(400, "invalid delivery");
  return { response: { status: 204 }, events: [{ ...payload, id: `delivery:${delivery}` }] };
}

globalThis.dexPlugin = { webhook };
