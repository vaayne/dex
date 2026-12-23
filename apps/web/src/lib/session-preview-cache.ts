import type { Item } from "../api/generated/types.gen";

const MAX_PREVIEW_SESSIONS = 20;

// Read-only last confirmed message window per session, shown while waiting for the first
// live snapshot after returning to a recently visited session. Never fed into the live reducer.
const cache = new Map<string, readonly Item[]>();
let epoch = 0;

export function previewCacheEpoch(): number {
  return epoch;
}

function cacheKey(botId: string, sessionId: number) {
  return `${botId}:${sessionId}`;
}

export function getSessionPreview(botId: string, sessionId: number): readonly Item[] | undefined {
  const key = cacheKey(botId, sessionId);
  const items = cache.get(key);

  if (!items) return undefined;

  // Refresh LRU recency.
  cache.delete(key);
  cache.set(key, items);

  return items;
}

export function setSessionPreview(botId: string, sessionId: number, items: readonly Item[]): void {
  const key = cacheKey(botId, sessionId);
  const confirmed = items.filter((item) => !("queued" in item && item.queued));

  if (cache.has(key)) cache.delete(key);

  cache.set(key, confirmed);

  if (cache.size > MAX_PREVIEW_SESSIONS) {
    const oldest = cache.keys().next().value;

    if (oldest !== undefined) cache.delete(oldest);
  }
}

export function deleteSessionPreview(botId: string, sessionId: number): void {
  epoch += 1;
  cache.delete(cacheKey(botId, sessionId));
}

export function clearAllSessionPreviews(): void {
  epoch += 1;
  cache.clear();
}
