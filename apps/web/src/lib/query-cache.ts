import type { QueryClient } from "@tanstack/react-query";
import { z } from "zod";

export const QUERY_CACHE_STORAGE_KEY = "dex.query-cache.v1";

const CACHE_VERSION = 1;
const MAX_AGE_MS = 7 * 24 * 60 * 60 * 1000;
const MAX_ENTRIES = 40;
const MAX_TASK_DETAIL_ENTRIES = 10;
const MAX_ENTRY_CHARS = 64 * 1024;
const MAX_TOTAL_CHARS = 512 * 1024;
const WRITE_DEBOUNCE_MS = 250;

// Explicit allowlist of workspace read queries safe to persist in localStorage.
// Never persist vault/secret lists, logs, uploads, raw source reads, or live sessions.
const PERSISTED_QUERY_IDS = new Set([
  "listBots",
  "getBot",
  "getSettings",
  "listModels",
  "getBoardAttention",
  "listHeldEvents",
  "listTasks",
  "getTask",
  "listSessions",
  "listRunners",
  "getHealth",
  "getSystemStatus",
  "listPrompts",
  "listArtifacts",
  "listAllAutomations",
  "listAutomations",
  "listPlugins",
  "listEventSubscriptions",
  "getSharedIntegrations",
  "getBotIntegrations",
  "listBotPluginTools",
]);

const keyHeadSchema = z.object({ _id: z.string() });

const storedEntrySchema = z.object({
  id: z.string(),
  queryKey: z.array(z.json()).min(1),
  updatedAt: z.number().finite(),
  data: z.json(),
});

const storedCacheSchema = z.object({
  version: z.literal(CACHE_VERSION),
  entries: z.array(storedEntrySchema),
});

const pendingCancelers = new Set<() => void>();
let clearing = false;

function defaultStorage(): Storage | undefined {
  try {
    return globalThis.localStorage;
  } catch {
    return undefined;
  }
}

function queryIdOf(queryKey: readonly unknown[]): string | undefined {
  if (queryKey.length === 0) return undefined;

  const parsed = keyHeadSchema.safeParse(queryKey[0]);

  if (!parsed.success) return undefined;

  return parsed.data["_id"];
}

function isPersistedQueryId(id: string | undefined): id is string {
  return id !== undefined && PERSISTED_QUERY_IDS.has(id);
}

/**
 * Restore allowlisted query snapshots from localStorage into the QueryClient.
 * Each restored entry is immediately marked invalidated (refetchType: "none") so
 * components render cached data in 0ms while TanStack Query silently revalidates
 * on mount or background prefetch even under staleTime: Infinity.
 */
export function hydrateQueryCache(
  client: QueryClient,
  storage: Storage | undefined = defaultStorage(),
  now: number = Date.now(),
): number {
  if (!storage) return 0;

  let raw: string | null;

  try {
    raw = storage.getItem(QUERY_CACHE_STORAGE_KEY);
  } catch {
    return 0;
  }

  if (!raw) return 0;

  let parsedJson: ReturnType<typeof JSON.parse>;

  try {
    parsedJson = JSON.parse(raw);
  } catch {
    return 0;
  }

  const parsed = storedCacheSchema.safeParse(parsedJson);

  if (!parsed.success) return 0;

  let restored = 0;

  for (const entry of parsed.data.entries) {
    if (!isPersistedQueryId(entry.id)) continue;

    if (queryIdOf(entry.queryKey) !== entry.id) continue;

    if (now - entry.updatedAt > MAX_AGE_MS || entry.updatedAt > now + MAX_AGE_MS) continue;

    if (client.getQueryState(entry.queryKey)?.data !== undefined) continue;

    client.setQueryData(entry.queryKey, entry.data, { updatedAt: entry.updatedAt });
    void client.invalidateQueries({ queryKey: entry.queryKey, exact: true, refetchType: "none" });
    restored += 1;
  }

  return restored;
}

function serializeCacheSnapshot(client: QueryClient): string | undefined {
  const candidates: { id: string; queryKey: readonly unknown[]; updatedAt: number; data: unknown }[] = [];

  for (const query of client.getQueryCache().getAll()) {
    if (query.state.status !== "success" || query.state.data === undefined) continue;

    const id = queryIdOf(query.queryKey);

    if (!isPersistedQueryId(id)) continue;

    candidates.push({
      id,
      queryKey: query.queryKey,
      updatedAt: query.state.dataUpdatedAt,
      data: query.state.data,
    });
  }

  candidates.sort((left, right) => right.updatedAt - left.updatedAt);

  const serializedEntries: string[] = [];
  let taskDetailCount = 0;
  let totalChars = 0;

  for (const candidate of candidates) {
    if (serializedEntries.length >= MAX_ENTRIES) break;

    if (candidate.id === "getTask") {
      if (taskDetailCount >= MAX_TASK_DETAIL_ENTRIES) continue;
    }

    let serialized: string;

    try {
      // JSON.stringify strips optional undefined properties (matching TanStack Query's hashKey),
      // whereas Zod's z.json() rejects undefined properties on live objects.
      serialized = JSON.stringify({
        id: candidate.id,
        queryKey: candidate.queryKey,
        updatedAt: candidate.updatedAt,
        data: candidate.data,
      });
    } catch {
      continue;
    }

    if (serialized.length > MAX_ENTRY_CHARS) continue;

    if (totalChars + serialized.length > MAX_TOTAL_CHARS) continue;

    serializedEntries.push(serialized);
    totalChars += serialized.length;

    if (candidate.id === "getTask") taskDetailCount += 1;
  }

  return `{"version":${CACHE_VERSION},"entries":[${serializedEntries.join(",")}]}`;
}

export function startQueryCachePersistence(
  client: QueryClient,
  storage: Storage | undefined = defaultStorage(),
): () => void {
  if (!storage) return () => {};

  let timer: ReturnType<typeof setTimeout> | undefined;
  let stopped = false;

  const cancelPending = () => {
    if (timer !== undefined) {
      clearTimeout(timer);
      timer = undefined;
    }
  };

  const flush = () => {
    cancelPending();

    if (stopped) return;

    const payload = serializeCacheSnapshot(client);

    if (payload === undefined) return;

    try {
      storage.setItem(QUERY_CACHE_STORAGE_KEY, payload);
    } catch {
      // Ignore quota errors or blocked storage so runtime navigation stays intact.
    }
  };

  const scheduleFlush = () => {
    if (stopped || timer !== undefined) return;

    timer = setTimeout(() => {
      timer = undefined;
      flush();
    }, WRITE_DEBOUNCE_MS);
  };

  const unsubscribe = client.getQueryCache().subscribe((event) => {
    if (clearing) return;

    const id = queryIdOf(event.query.queryKey);

    if (!isPersistedQueryId(id)) return;

    if (event.type === "removed") {
      scheduleFlush();

      return;
    }

    if (event.type === "updated" && event.action.type === "success") scheduleFlush();
  });

  const onPageHide = () => flush();

  const onVisibilityChange = () => {
    if (document.visibilityState === "hidden") flush();
  };

  pendingCancelers.add(cancelPending);

  if (typeof window !== "undefined") window.addEventListener("pagehide", onPageHide);

  if (typeof document !== "undefined") document.addEventListener("visibilitychange", onVisibilityChange);

  return () => {
    stopped = true;
    cancelPending();
    pendingCancelers.delete(cancelPending);
    unsubscribe();

    if (typeof window !== "undefined") window.removeEventListener("pagehide", onPageHide);

    if (typeof document !== "undefined") document.removeEventListener("visibilitychange", onVisibilityChange);
  };
}

export function clearPersistedQueryCache(
  client?: QueryClient,
  storage: Storage | undefined = defaultStorage(),
): void {
  clearing = true;

  try {
    client?.clear();
  } finally {
    clearing = false;
  }

  for (const cancel of pendingCancelers) cancel();

  try {
    storage?.removeItem(QUERY_CACHE_STORAGE_KEY);
  } catch {
    // Ignore storage removal errors.
  }
}
