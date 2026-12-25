import { base64UrlDecode, utf8Decode } from "./base64";
import { cleanText, normalizeAccount, validMessageId, type ParsedMessage } from "./cache";

export const GMAIL_BASE = "https://gmail.googleapis.com/gmail/v1/users/me";

export interface Profile {
  emailAddress: string;
  historyId: string;
}

export interface ListPage {
  status: number;
  ids: string[];
  nextPageToken: string | null;
}

export interface HistoryItem {
  kind: "add" | "delete";
  id: string;
}

export interface HistoryPage {
  status: number;
  items: HistoryItem[];
  nextPageToken: string | null;
  historyId: string;
}

export interface FetchedMessage {
  status: number;
  raw: Record<string, unknown> | null;
}

async function safeLog(message: string): Promise<void> {
  try {
    await dex.log.warn(message);
  } catch {
    // Diagnostics must not change sync semantics.
  }
}

function query(values: [string, string | number | null | undefined][]): string {
  const parts: string[] = [];
  for (const [name, value] of values) {
    if (value === null || value === undefined || value === "") continue;
    parts.push(`${name}=${encodeURIComponent(String(value))}`);
  }
  return parts.length ? `?${parts.join("&")}` : "";
}

async function requestJson(
  credential: string,
  path: string,
): Promise<{ status: number; body: Record<string, unknown> | null }> {
  let response;
  try {
    response = await dex.fetch({
      url: `${GMAIL_BASE}${path}`,
      method: "GET",
      credential,
    });
  } catch {
    await safeLog("Gmail fetch failed before this poll page was saved");
    throw new Error("Gmail request failed or exceeded the response limit; this poll page was not saved");
  }
  if (response.status === 404) return { status: 404, body: null };
  if (response.status !== 200) {
    await safeLog(`Gmail API returned HTTP ${response.status}; poll page not saved`);
    throw new Error(`Gmail API returned HTTP ${response.status}; this poll page was not saved`);
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(response.body);
  } catch {
    await safeLog("Gmail API response was not valid JSON; poll page not saved");
    throw new Error("Gmail API response was invalid; this poll page was not saved");
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    throw new Error("Gmail API response had an unexpected shape");
  }
  return { status: 200, body: parsed as Record<string, unknown> };
}

function historyIdString(value: unknown): string {
  if (typeof value === "string" && /^[0-9]{1,32}$/.test(value)) return value;
  if (typeof value === "number" && Number.isSafeInteger(value) && value >= 0) return String(value);
  return "";
}

function pageTokenString(value: unknown): string | null {
  if (value === undefined || value === null) return null;
  if (typeof value !== "string" || value.length > 2048) {
    throw new Error("Gmail returned an invalid page token");
  }
  return value;
}

export async function getProfile(credential: string): Promise<Profile> {
  const response = await requestJson(credential, "/profile");
  if (response.status === 404 || !response.body) throw new Error("Gmail profile not found");
  const emailAddress = response.body.emailAddress;
  const historyId = historyIdString(response.body.historyId);
  if (typeof emailAddress !== "string" || !normalizeAccount(emailAddress) || !historyId) {
    throw new Error("Gmail profile did not include an account and history ID");
  }
  return { emailAddress: normalizeAccount(emailAddress), historyId };
}

export async function listMessageIds(credential: string, pageToken: string | null): Promise<ListPage> {
  const response = await requestJson(
    credential,
    `/messages${query([
      ["maxResults", 20],
      ["pageToken", pageToken],
    ])}`,
  );
  if (response.status === 404 || !response.body) return { status: 404, ids: [], nextPageToken: null };
  const raw = response.body.messages;
  const ids: string[] = [];
  if (raw !== undefined) {
    if (!Array.isArray(raw)) throw new Error("Gmail returned an invalid message list");
    for (const item of raw) {
      const id = item && typeof item === "object" ? (item as Record<string, unknown>).id : undefined;
      if (validMessageId(id)) ids.push(id);
      else throw new Error("Gmail returned an invalid message ID");
    }
  }
  return { status: 200, ids, nextPageToken: pageTokenString(response.body.nextPageToken) };
}

export async function getMessage(credential: string, id: string): Promise<FetchedMessage> {
  if (!validMessageId(id)) throw new Error("Invalid Gmail message ID");
  const response = await requestJson(credential, `/messages/${encodeURIComponent(id)}${query([["format", "full"]])}`);
  if (response.status === 404 || !response.body) return { status: 404, raw: null };
  return { status: 200, raw: response.body };
}

function historyItems(entry: Record<string, unknown>): HistoryItem[] {
  const items: HistoryItem[] = [];
  const added = entry.messagesAdded;
  if (Array.isArray(added)) {
    for (const item of added) {
      const message = item && typeof item === "object" ? (item as Record<string, unknown>).message : null;
      const id = message && typeof message === "object" ? (message as Record<string, unknown>).id : undefined;
      if (validMessageId(id)) items.push({ kind: "add", id });
    }
  }
  const deleted = entry.messagesDeleted;
  if (Array.isArray(deleted)) {
    for (const item of deleted) {
      const message = item && typeof item === "object" ? (item as Record<string, unknown>).message : null;
      const id = message && typeof message === "object" ? (message as Record<string, unknown>).id : undefined;
      if (validMessageId(id)) items.push({ kind: "delete", id });
    }
  }
  return items;
}

export async function listHistory(
  credential: string,
  startHistoryId: string,
  pageToken: string | null,
): Promise<HistoryPage> {
  const response = await requestJson(
    credential,
    `/history${query([
      ["startHistoryId", startHistoryId],
      ["maxResults", 100],
      ["pageToken", pageToken],
    ])}`,
  );
  if (response.status === 404 || !response.body) {
    return { status: 404, items: [], nextPageToken: null, historyId: "" };
  }
  const items: HistoryItem[] = [];
  const raw = response.body.history;
  if (raw !== undefined) {
    if (!Array.isArray(raw)) throw new Error("Gmail returned an invalid history list");
    for (const entry of raw) {
      if (!entry || typeof entry !== "object" || Array.isArray(entry)) continue;
      for (const item of historyItems(entry as Record<string, unknown>)) items.push(item);
    }
  }
  const current = historyIdString(response.body.historyId);
  if (!current) throw new Error("Gmail history response did not include a history ID");
  return { status: 200, items, nextPageToken: pageTokenString(response.body.nextPageToken), historyId: current };
}

function headersOf(payload: Record<string, unknown>): Record<string, string> {
  const out: Record<string, string> = {};
  const raw = payload.headers;
  if (!Array.isArray(raw)) return out;
  for (const item of raw) {
    if (!item || typeof item !== "object") continue;
    const entry = item as Record<string, unknown>;
    if (typeof entry.name !== "string" || typeof entry.value !== "string") continue;
    const name = entry.name.toLowerCase();
    if (!(name in out)) out[name] = cleanText(entry.value, 4000).trim();
  }
  return out;
}

function headerAddress(value: string): string {
  if (!value) return "";
  const angle = /<([^<>\s]+@[^<>\s]+)>/.exec(value);
  const candidate = angle ? angle[1] : value;
  const bare = /([^\s,;<>"()]+@[^\s,;<>"()]+)/.exec(candidate);
  return bare ? normalizeAccount(bare[1]) : "";
}

function decodeHtml(value: string): string {
  return value
    .replace(/<\s*(script|style)\b[^>]*>[\s\S]*?<\s*\/\s*\1\s*>/gi, " ")
    .replace(/<\s*br\s*\/?\s*>/gi, "\n")
    .replace(/<\s*\/\s*(p|div|li|tr|h[1-6])\s*>/gi, "\n")
    .replace(/<[^>]*>/g, " ")
    .replace(/&nbsp;/gi, " ")
    .replace(/&lt;/gi, "<")
    .replace(/&gt;/gi, ">")
    .replace(/&quot;/gi, '"')
    .replace(/&#39;/gi, "'")
    .replace(/&amp;/gi, "&")
    .replace(/[ \t]+\n/g, "\n")
    .replace(/\n{3,}/g, "\n\n")
    .trim();
}

function collectBodies(payload: unknown, plain: string[], html: string[]): void {
  if (!payload || typeof payload !== "object" || Array.isArray(payload)) return;
  const part = payload as Record<string, unknown>;
  const filename = typeof part.filename === "string" ? part.filename : "";
  const body = part.body && typeof part.body === "object" ? (part.body as Record<string, unknown>) : null;
  const attachment = body && typeof body.attachmentId === "string" && body.attachmentId.length > 0;
  if (!filename && !attachment) {
    const mime = typeof part.mimeType === "string" ? part.mimeType.toLowerCase() : "";
    const data = body && typeof body.data === "string" ? body.data : "";
    if (data) {
      const text = utf8Decode(base64UrlDecode(data));
      if (mime === "text/plain") plain.push(text);
      else if (mime === "text/html") html.push(text);
    }
  }
  if (Array.isArray(part.parts)) {
    for (const child of part.parts) collectBodies(child, plain, html);
  }
}

export function extractBody(payload: unknown): string {
  const plain: string[] = [];
  const html: string[] = [];
  collectBodies(payload, plain, html);
  if (plain.length > 0) return cleanText(plain.join("\n\n"));
  if (html.length > 0) return cleanText(html.map(decodeHtml).filter(Boolean).join("\n\n"));
  return "";
}

export function parseGmailMessage(raw: Record<string, unknown>, requestedId: string): ParsedMessage {
  const id = raw.id;
  if (!validMessageId(id) || id !== requestedId) throw new Error("Gmail returned a different message ID");
  const payload = raw.payload && typeof raw.payload === "object" && !Array.isArray(raw.payload)
    ? (raw.payload as Record<string, unknown>)
    : {};
  const headers = headersOf(payload);
  const internalRaw = raw.internalDate;
  let internalDate = typeof internalRaw === "string" ? Number(internalRaw) : typeof internalRaw === "number" ? internalRaw : NaN;
  if (!Number.isFinite(internalDate) || internalDate <= 0 || internalDate > 8_640_000_000_000_000) internalDate = Date.now();
  internalDate = Math.trunc(internalDate);
  const labels: string[] = [];
  if (Array.isArray(raw.labelIds)) {
    for (const label of raw.labelIds) {
      if (typeof label === "string" && label) labels.push(label);
    }
  }
  const replyTo = headers["reply-to"] ?? "";
  const from = headers["from"] ?? "";
  const threadId = typeof raw.threadId === "string" ? raw.threadId : "";
  const bodyText = extractBody(payload);
  const snippet = typeof raw.snippet === "string" ? raw.snippet : "";
  return {
    id,
    threadId,
    labelIds: labels,
    from,
    fromAddress: headerAddress(from),
    replyTo,
    replyToAddress: headerAddress(replyTo),
    to: headers["to"] ?? "",
    cc: headers["cc"] ?? "",
    subject: headers["subject"] ?? "",
    date: headers["date"] ?? "",
    internalDate,
    occurredAt: new Date(internalDate).toISOString(),
    snippet,
    messageId: headers["message-id"] ?? "",
    references: headers["references"] ?? "",
    inReplyTo: headers["in-reply-to"] ?? "",
    body: bodyText,
  };
}
