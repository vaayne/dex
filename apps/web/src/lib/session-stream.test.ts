import { QueryClient, QueryObserver } from "@tanstack/react-query";
import { expect, test } from "vite-plus/test";
import {
  getSessionContextDetailsQueryKey,
  getSessionContextQueryKey,
} from "../api/generated/@tanstack/react-query.gen";
import type { SessionEvent } from "../api/generated/types.gen";
import { refreshSessionContext } from "./session-stream";

test("the context panel reads on open and refreshes only for settled changes while open", async () => {
  const client = new QueryClient();
  const path = { botId: "default", sessionId: 1 };
  let reads = 0;

  const options = {
    queryKey: getSessionContextQueryKey({ path }),
    queryFn: () => Promise.resolve(++reads),
  };

  const panel = new QueryObserver(client, { ...options, enabled: false });
  const unsubscribe = panel.subscribe(() => {});
  const turnFinished: SessionEvent = { type: "run", running: false };

  const compacted: SessionEvent = {
    type: "item",
    item: { kind: "boundary", id: "compact", boundary: "compaction" },
  };

  const reset: SessionEvent = {
    type: "item",
    item: { kind: "boundary", id: "reset", boundary: "reset" },
  };

  try {
    await refreshSessionContext(client, path, turnFinished);
    expect(reads).toBe(0);

    panel.setOptions({ ...options, enabled: true });
    expect(reads).toBe(1);
    await refreshSessionContext(client, path, { type: "append", id: "reply", text: "more" });
    await refreshSessionContext(client, path, {
      type: "item",
      item: { kind: "boundary", id: "compact", boundary: "compaction", status: "pending" },
    });
    expect(reads).toBe(1);

    await refreshSessionContext(client, path, turnFinished);
    expect(panel.getCurrentResult().data).toBe(2);
    await refreshSessionContext(client, path, compacted);
    expect(panel.getCurrentResult().data).toBe(3);
    await refreshSessionContext(client, path, reset);
    expect(panel.getCurrentResult().data).toBe(4);

    panel.setOptions({ ...options, enabled: false });
    await refreshSessionContext(client, path, { type: "snapshot", items: [], running: false });
    expect(reads).toBe(4);
  } finally {
    unsubscribe();
    client.clear();
  }
});

test("the open panel discards an initial read started before the turn settled", async () => {
  const client = new QueryClient();
  const path = { botId: "default", sessionId: 1 };
  const initial = Promise.withResolvers<string>();
  let reads = 0;

  const panel = new QueryObserver(client, {
    queryKey: getSessionContextQueryKey({ path }),
    queryFn: () => (++reads === 1 ? initial.promise : Promise.resolve("current")),
  });

  const unsubscribe = panel.subscribe(() => {});

  try {
    const refresh = refreshSessionContext(client, path, { type: "run", running: false });

    initial.resolve("previous turn");
    await refresh;
    expect(panel.getCurrentResult().data).toBe("current");
  } finally {
    unsubscribe();
    client.clear();
  }
});

test("snapshot refresh discards delayed inspector reads and leaves other sessions alone", async () => {
  const client = new QueryClient();
  const path = { botId: "default", sessionId: 7 };
  const initial = Promise.withResolvers<string>();
  let reads = 0;

  const options = {
    queryKey: getSessionContextDetailsQueryKey({ path }),
    queryFn: () => (++reads === 1 ? initial.promise : Promise.resolve("current")),
  };

  const other = getSessionContextDetailsQueryKey({ path: { ...path, botId: "other" } });
  client.setQueryData(other, "other");
  const panel = new QueryObserver(client, options);
  const unsubscribe = panel.subscribe(() => {});

  try {
    const refresh = refreshSessionContext(client, path, { type: "snapshot", items: [], running: false });
    initial.resolve("old");
    await refresh;
    expect(panel.getCurrentResult().data).toBe("current");
    await refreshSessionContext(client, path, {
      type: "item",
      item: { kind: "boundary", id: "reset", boundary: "reset" },
    });
    await refreshSessionContext(client, path, {
      type: "item",
      item: { kind: "boundary", id: "compact", boundary: "compaction" },
    });
    expect(reads).toBe(4);
    expect(client.getQueryState(other)?.isInvalidated).toBe(false);
  } finally {
    unsubscribe();
    client.clear();
  }
});
