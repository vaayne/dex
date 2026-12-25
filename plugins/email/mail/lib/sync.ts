import {
  clipRunes,
  normalizeAccount,
  removeCachedMessage,
  storeParsedMessage,
  validNamespace,
  type AuthorizedMailScope,
  type CachedMessageMeta,
} from "./cache";
import type { EventDelivery, PollRequest, PollResult } from "./dex";
import { getMessage, getProfile, listHistory, listMessageIds, parseGmailMessage } from "./gmail";

const MAX_EVENTS = 100;
const MAX_FETCHES = 20;
const MAX_ITEMS = 200;

type SyncConfig = {
  account: string;
  notify: boolean;
};

type Progress = {
  pageToken: string | null;
  skip: number;
};

type ListCursor = {
  v: 1;
  phase: "baseline";
  ns: string;
  account: string;
  baselineHistoryId: string;
  listPage?: string;
};

type CatchupCursor = {
  v: 1;
  phase: "catchup";
  ns: string;
  account: string;
  baselineHistoryId: string;
  progress?: Progress;
};

type ReadyCursor = {
  v: 1;
  phase: "ready";
  ns: string;
  account: string;
  historyId: string;
  progress?: Progress;
};

type MailCursor = ListCursor | CatchupCursor | ReadyCursor;

function readConfig(raw: unknown): SyncConfig {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) throw new Error("Email subscription config is missing");
  const config = raw as Record<string, unknown>;
  const account = normalizeAccount(config.account);
  if (!account) throw new Error("Email subscription requires a valid account address");
  if (config.notify !== undefined && typeof config.notify !== "boolean") {
    throw new Error("Email notifications must be a boolean");
  }
  return { account, notify: config.notify === true };
}

function readProgress(raw: unknown): Progress | undefined {
  if (raw === undefined || raw === null) return undefined;
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) throw new Error("Invalid email sync cursor progress");
  const value = raw as Record<string, unknown>;
  let pageToken: string | null = null;
  if (value.pageToken !== undefined && value.pageToken !== null) {
    if (typeof value.pageToken !== "string" || value.pageToken.length > 2048) {
      throw new Error("Invalid email sync page token");
    }
    pageToken = value.pageToken;
  }
  const skip = value.skip;
  if (typeof skip !== "number" || !Number.isSafeInteger(skip) || skip < 0 || skip > 10_000_000) {
    throw new Error("Invalid email sync page position");
  }
  return { pageToken, skip };
}

function historyIdValue(raw: unknown): string {
  if (typeof raw !== "string" || !/^[0-9]{1,32}$/.test(raw)) throw new Error("Invalid email sync history ID");
  return raw;
}

function readCursor(raw: unknown, account: string): MailCursor {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) throw new Error("Invalid email sync cursor");
  const cursor = raw as Record<string, unknown>;
  if (cursor.v !== 1) throw new Error("Unsupported email sync cursor version");
  const ns = cursor.ns;
  if (!validNamespace(ns)) throw new Error("Invalid email cache namespace");
  const cursorAccount = normalizeAccount(cursor.account);
  if (!cursorAccount || cursorAccount !== account) {
    throw new Error("Subscription account changed; create a new subscription");
  }
  const phase = cursor.phase;
  if (phase === "baseline") {
    const baselineHistoryId = historyIdValue(cursor.baselineHistoryId);
    let listPage: string | undefined;
    if (cursor.listPage !== undefined && cursor.listPage !== null) {
      if (typeof cursor.listPage !== "string" || cursor.listPage.length > 2048) {
        throw new Error("Invalid email baseline page token");
      }
      listPage = cursor.listPage;
    }
    const out: ListCursor = { v: 1, phase, ns, account, baselineHistoryId };
    if (listPage !== undefined) out.listPage = listPage;
    return out;
  }
  if (phase === "catchup") {
    const out: CatchupCursor = {
      v: 1,
      phase,
      ns,
      account,
      baselineHistoryId: historyIdValue(cursor.baselineHistoryId),
    };
    const progress = readProgress(cursor.progress);
    if (progress) out.progress = progress;
    return out;
  }
  if (phase === "ready") {
    const out: ReadyCursor = { v: 1, phase, ns, account, historyId: historyIdValue(cursor.historyId) };
    const progress = readProgress(cursor.progress);
    if (progress) out.progress = progress;
    return out;
  }
  throw new Error("Invalid email sync phase");
}

export function shouldNotifyMessage(labels: string[]): boolean {
  const set = new Set(labels);
  if (set.has("DRAFT") || set.has("SPAM") || set.has("TRASH")) return false;
  // A message sent by the bound account appears with SENT. Keep it when it also
  // arrived in INBOX (self-addressed mail); suppress outbound-only copies.
  if (set.has("SENT") && !set.has("INBOX")) return false;
  return true;
}

function buildEvent(meta: CachedMessageMeta, account: string): EventDelivery {
  const title = clipRunes(meta.subject || "(no subject)", 200);
  const summary = clipRunes(meta.snippet || "", 2000);
  const occurred = Number.isFinite(Date.parse(meta.occurredAt))
    ? meta.occurredAt
    : new Date().toISOString();
  return {
    type: "email.received",
    changeKey: `mail:${meta.id}`,
    objects: [{ type: "email", key: meta.id }],
    occurredAt: occurred,
    title,
    summary,
    url: `https://mail.google.com/mail/u/?authuser=${encodeURIComponent(account)}#all/${encodeURIComponent(meta.id)}`,
  };
}

function newBaseline(profileHistoryId: string, account: string, ns: string): ListCursor {
  return { v: 1, phase: "baseline", ns, account, baselineHistoryId: profileHistoryId };
}

async function storeOrRemove(
  scope: AuthorizedMailScope,
  credential: string,
  id: string,
): Promise<CachedMessageMeta | null> {
  const fetched = await getMessage(credential, id);
  if (fetched.status === 404 || !fetched.raw) {
    await removeCachedMessage(scope, id);
    return null;
  }
  const parsed = parseGmailMessage(fetched.raw, id);
  return await storeParsedMessage(scope, parsed);
}

async function processBaselineList(
  cursor: ListCursor,
  config: SyncConfig,
  credential: string,
): Promise<PollResult<MailCursor>> {
  const page = await listMessageIds(credential, cursor.listPage ?? null);
  if (page.status !== 200) throw new Error("Gmail message list is unavailable for this account");
  const scope: AuthorizedMailScope = { account: config.account, namespace: cursor.ns };
  for (const id of page.ids) {
    await storeOrRemove(scope, credential, id);
  }
  if (page.nextPageToken) {
    return {
      events: [],
      cursor: { ...cursor, listPage: page.nextPageToken },
      again: true,
    };
  }
  return {
    events: [],
    cursor: {
      v: 1,
      phase: "catchup",
      ns: cursor.ns,
      account: cursor.account,
      baselineHistoryId: cursor.baselineHistoryId,
    },
    again: true,
  };
}

async function processHistory(
  cursor: CatchupCursor | ReadyCursor,
  profileHistoryId: string,
  config: SyncConfig,
  credential: string,
  emit: boolean,
): Promise<PollResult<MailCursor>> {
  const startHistoryId = cursor.phase === "ready" ? cursor.historyId : cursor.baselineHistoryId;
  const progress = cursor.progress;
  const pageToken = progress?.pageToken ?? null;
  const page = await listHistory(credential, startHistoryId, pageToken);
  if (page.status === 404) {
    // Only an expired history baseline triggers a silent full rebuild; one missing
    // message is handled separately without abandoning the cache namespace.
    const ns = await dex.crypto.randomUUID();
    if (!validNamespace(ns)) throw new Error("Could not create an email cache namespace");
    return { events: [], cursor: newBaseline(profileHistoryId, config.account, ns), again: true };
  }

  const scope: AuthorizedMailScope = { account: config.account, namespace: cursor.ns };
  const events: EventDelivery[] = [];
  let fetches = 0;
  let processed = 0;
  let index = Math.min(progress?.skip ?? 0, page.items.length);

  for (; index < page.items.length; index++) {
    if (events.length >= MAX_EVENTS || fetches >= MAX_FETCHES || processed >= MAX_ITEMS) break;
    const item = page.items[index];
    if (item.kind === "delete") {
      await removeCachedMessage(scope, item.id);
      processed++;
      continue;
    }
    fetches++;
    processed++;
    const meta = await storeOrRemove(scope, credential, item.id);
    if (meta && emit && shouldNotifyMessage(meta.labelIds)) events.push(buildEvent(meta, config.account));
  }

  if (index < page.items.length) {
    const nextCursor: ReadyCursor | CatchupCursor = {
      ...cursor,
      progress: { pageToken, skip: index },
    };
    return { events, cursor: nextCursor, again: true };
  }

  if (page.nextPageToken) {
    const nextCursor: ReadyCursor | CatchupCursor = {
      ...cursor,
      progress: { pageToken: page.nextPageToken, skip: 0 },
    };
    return { events, cursor: nextCursor, again: true };
  }

  const ready: ReadyCursor = {
    v: 1,
    phase: "ready",
    ns: cursor.ns,
    account: cursor.account,
    historyId: page.historyId,
  };
  return { events, cursor: ready, again: false };
}

export async function poll(request: PollRequest<MailCursor>): Promise<PollResult<MailCursor>> {
  const config = readConfig(request.config);
  const credential = request.credentials?.gmailAccessToken;
  if (typeof credential !== "string" || !credential) {
    throw new Error("Gmail access token is not configured for this subscription");
  }

  const profile = await getProfile(credential);
  if (normalizeAccount(profile.emailAddress) !== config.account) {
    throw new Error("Gmail profile account does not match the subscription account; create a new subscription");
  }

  const rawCursor = request.cursor;
  if (rawCursor === null || rawCursor === undefined) {
    const ns = await dex.crypto.randomUUID();
    if (!validNamespace(ns)) throw new Error("Could not create an email cache namespace");
    return { events: [], cursor: newBaseline(profile.historyId, config.account, ns), again: true };
  }

  const cursor = readCursor(rawCursor, config.account);
  if (cursor.phase === "baseline") {
    return await processBaselineList(cursor, config, credential);
  }
  if (cursor.phase === "catchup") {
    return await processHistory(cursor, profile.historyId, config, credential, false);
  }
  return await processHistory(cursor, profile.historyId, config, credential, config.notify);
}
