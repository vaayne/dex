import { QueryClient } from "@tanstack/react-query";
import { afterEach, describe, expect, test, vi } from "vite-plus/test";
import { listTasksOptions } from "../api/generated/@tanstack/react-query.gen";
import {
  clearPersistedQueryCache,
  hydrateQueryCache,
  QUERY_CACHE_STORAGE_KEY,
  startQueryCachePersistence,
} from "./query-cache";

function memoryStorage(): Storage {
  const map = new Map<string, string>();

  return {
    get length() {
      return map.size;
    },
    clear() {
      map.clear();
    },
    getItem(key) {
      return map.get(key) ?? null;
    },
    key(index) {
      return [...map.keys()][index] ?? null;
    },
    removeItem(key) {
      map.delete(key);
    },
    setItem(key, value) {
      map.set(key, value);
    },
  };
}

describe("query cache persistence", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  test("persists allowlisted workspace queries and skips sensitive/excluded ones", () => {
    vi.useFakeTimers();
    const storage = memoryStorage();
    const client = new QueryClient();
    const stop = startQueryCachePersistence(client, storage);

    try {
      client.setQueryData([{ _id: "listBots" }], { bots: [{ id: "default", name: "Dex" }] });
      client.setQueryData([{ _id: "getSettings" }], { providers: [] });
      client.setQueryData([{ _id: "listTasks", query: { includeClosed: true } }], { tasks: [] });
      client.setQueryData([{ _id: "listRunners" }], { runners: [] });
      client.setQueryData([{ _id: "getTask", path: { taskKey: "T-1" } }], { task: { key: "T-1" } });

      // Sensitive or excluded queries must never be written to localStorage.
      client.setQueryData([{ _id: "listVault" }], { secrets: [{ name: "API_KEY" }] });
      client.setQueryData([{ _id: "getOnePassword" }], { token: "secret" });
      client.setQueryData([{ _id: "getSystemLogs" }], { entries: ["log"] });
      client.setQueryData([{ _id: "getSession", path: { botId: "default", sessionId: 1 } }], { id: 1 });
      client.setQueryData([{ _id: "getArtifactVersion" }], { content: "blob" });

      vi.advanceTimersByTime(300);

      const raw = storage.getItem(QUERY_CACHE_STORAGE_KEY);

      expect(raw).not.toBeNull();
      const parsed = JSON.parse(raw!);
      const ids = parsed.entries.map((entry: { id: string }) => entry.id);

      expect(ids).toContain("listBots");
      expect(ids).toContain("getSettings");
      expect(ids).toContain("listTasks");
      expect(ids).toContain("listRunners");
      expect(ids).toContain("getTask");

      expect(ids).not.toContain("listVault");
      expect(ids).not.toContain("getOnePassword");
      expect(ids).not.toContain("getSystemLogs");
      expect(ids).not.toContain("getSession");
      expect(ids).not.toContain("getArtifactVersion");
    } finally {
      stop();
    }
  });

  test("hydrates entries with original updatedAt, marks them invalidated, and skips existing/expired/corrupt data", () => {
    const storage = memoryStorage();
    const client = new QueryClient();
    const now = 1_700_000_000_000;
    const recent = now - 60_000;
    const expired = now - 8 * 24 * 60 * 60 * 1000;

    client.setQueryData([{ _id: "getSettings" }], { fresh: true }, { updatedAt: now });

    storage.setItem(
      QUERY_CACHE_STORAGE_KEY,
      JSON.stringify({
        version: 1,
        entries: [
          { id: "listBots", queryKey: [{ _id: "listBots" }], updatedAt: recent, data: { bots: [] } },
          {
            id: "getSettings",
            queryKey: [{ _id: "getSettings" }],
            updatedAt: recent,
            data: { fresh: false },
          },
          { id: "listTasks", queryKey: [{ _id: "listTasks" }], updatedAt: expired, data: { tasks: [] } },
          { id: "listVault", queryKey: [{ _id: "listVault" }], updatedAt: recent, data: { secrets: [] } },
        ],
      }),
    );

    const restored = hydrateQueryCache(client, storage, now);

    expect(restored).toBe(1);
    expect(client.getQueryData([{ _id: "listBots" }])).toEqual({ bots: [] });
    expect(client.getQueryState([{ _id: "listBots" }])?.dataUpdatedAt).toBe(recent);
    expect(client.getQueryState([{ _id: "listBots" }])?.isInvalidated).toBe(true);
    expect(client.getQueryData([{ _id: "getSettings" }])).toEqual({ fresh: true });
    expect(client.getQueryData([{ _id: "listTasks" }])).toBeUndefined();
    expect(client.getQueryData([{ _id: "listVault" }])).toBeUndefined();

    storage.setItem(QUERY_CACHE_STORAGE_KEY, "{not-valid-json");
    expect(hydrateQueryCache(new QueryClient(), storage, now)).toBe(0);

    storage.setItem(QUERY_CACHE_STORAGE_KEY, JSON.stringify({ version: 99, entries: [] }));
    expect(hydrateQueryCache(new QueryClient(), storage, now)).toBe(0);
  });

  test("caps getTask details, total entries, and entry size by recency", () => {
    vi.useFakeTimers();
    const storage = memoryStorage();
    const client = new QueryClient();
    const stop = startQueryCachePersistence(client, storage);
    const base = 1_700_000_000_000;

    try {
      for (let i = 0; i < 14; i += 1) {
        client.setQueryData(
          [{ _id: "getTask", path: { taskKey: `T-${i}` } }],
          { task: { key: `T-${i}` } },
          { updatedAt: base + i },
        );
      }

      // Oversized entry (>64 KiB) must be dropped.
      client.setQueryData(
        [{ _id: "listPrompts" }],
        { prompts: [{ id: "big", body: "x".repeat(70 * 1024) }] },
        { updatedAt: base + 100 },
      );

      for (let i = 0; i < 35; i += 1) {
        client.setQueryData(
          [{ _id: "getBot", path: { botId: `bot-${i}` } }],
          { id: `bot-${i}` },
          { updatedAt: base + 200 + i },
        );
      }

      vi.advanceTimersByTime(300);

      const parsed = JSON.parse(storage.getItem(QUERY_CACHE_STORAGE_KEY)!);
      // SAFETY: serialized directly by startQueryCachePersistence with { id, queryKey: [{ path }] }.
      const entries = parsed.entries as { id: string; queryKey: [{ path?: { taskKey?: string } }] }[];

      const taskKeys: (string | undefined)[] = [];

      for (const entry of entries) {
        if (entry.id === "getTask") taskKeys.push(entry.queryKey[0].path?.taskKey);
      }

      expect(entries.length).toBeLessThanOrEqual(40);
      expect(taskKeys.length).toBeLessThanOrEqual(10);
      expect(entries.some((entry) => entry.id === "listPrompts")).toBe(false);
    } finally {
      stop();
    }
  });

  test("clearPersistedQueryCache cancels pending writes, deletes storage, and clears client", () => {
    vi.useFakeTimers();
    const storage = memoryStorage();
    const client = new QueryClient();
    const stop = startQueryCachePersistence(client, storage);

    try {
      storage.setItem(QUERY_CACHE_STORAGE_KEY, JSON.stringify({ version: 1, entries: [] }));
      client.setQueryData([{ _id: "listBots" }], { bots: [] });

      clearPersistedQueryCache(client, storage);
      vi.advanceTimersByTime(500);

      expect(storage.getItem(QUERY_CACHE_STORAGE_KEY)).toBeNull();
      expect(client.getQueryData([{ _id: "listBots" }])).toBeUndefined();
    } finally {
      stop();
    }
  });

  test("persists and re-hydrates queries whose keys and data contain undefined properties", () => {
    vi.useFakeTimers();
    const storage = memoryStorage();
    const client = new QueryClient();
    const stop = startQueryCachePersistence(client, storage);
    const key = listTasksOptions({ query: { botId: undefined, includeClosed: true } }).queryKey;

    try {
      client.setQueryData(key, {
        tasks: [
          {
            id: "id-1",
            key: "T-1",
            number: 1,
            title: "Task with optional undefined fields",
            status: "ready",
            assigneeBotId: "default",
            revision: 1,
            blocked: false,
            blockerCount: 0,
            createdAt: 1,
            updatedAt: 2,
            goal: undefined,
          },
        ],
      });

      vi.advanceTimersByTime(300);

      const rehydratedClient = new QueryClient();
      const restored = hydrateQueryCache(rehydratedClient, storage);

      expect(restored).toBe(1);
      expect(rehydratedClient.getQueryData(key)).toEqual({
        tasks: [
          {
            id: "id-1",
            key: "T-1",
            number: 1,
            title: "Task with optional undefined fields",
            status: "ready",
            assigneeBotId: "default",
            revision: 1,
            blocked: false,
            blockerCount: 0,
            createdAt: 1,
            updatedAt: 2,
          },
        ],
      });
    } finally {
      stop();
    }
  });
});
