import { useEffect } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { checkSession } from "./session";

const queries = new Map([
  ["bots", ["listBots", "getBot"]],
  ["projects", ["listProjects", "getProject"]],
  ["settings", ["getSettings", "listModels", "getToolModels", "getGlobalToolModels"]],
  // Live CLI requests can change while the session stays active.
  ["sessions", ["listWorkSessions", "listSessions", "getMainSession", "getSession"]],
  ["board", ["listWorkSessions", "getBoardAttention", "listHeldEvents", "listTasks", "getTask"]],
  ["automations", ["listAutomationResults", "listAutomations", "listAllAutomations", "listAutomationRuns"]],
  ["prompts", ["listPrompts", "getPrompt"]],
  ["artifacts", ["listArtifacts", "listArtifactVersions"]],
]);

async function invalidateTopics(client: QueryClient, dirty: Iterable<string>) {
  const ids = [...new Set(Array.from(dirty).flatMap((topic) => queries.get(topic) ?? []))];

  await Promise.all(
    ids.map(async (_id) => {
      const queryKey = [{ _id }];

      // Activity also publishes bots. Let an initial Bot read finish its own retries.
      if (_id === "getBot")
        return client.invalidateQueries({ queryKey, predicate: (q) => q.state.data !== undefined });

      // Invalidation does not restart an initial fetch. Its result can predate the change.
      await client.cancelQueries({
        queryKey,
        fetchStatus: "fetching",
        predicate: (q) => q.state.data === undefined,
      });
      await client.invalidateQueries({ queryKey });
    }),
  );
}

export function invalidatePrompts(client: QueryClient) {
  return invalidateTopics(client, ["prompts"]);
}

export function invalidateTasks(client: QueryClient) {
  return invalidateTopics(client, ["board"]);
}

export function useChangeStream(enabled = true) {
  const client = useQueryClient();

  useEffect(() => {
    if (!enabled) return;

    const stream = new EventSource("/api/events/stream");
    const dirty = new Set<string>();
    let timer: ReturnType<typeof setTimeout> | undefined;

    function queue(received: Iterable<string>) {
      for (const topic of received) dirty.add(topic);

      if (dirty.size === 0 || timer !== undefined) return;

      timer = setTimeout(() => {
        timer = undefined;
        void invalidateTopics(client, dirty);
        dirty.clear();
      }, 50);
    }

    // The browser reconnects automatically. Reload all covered queries on each connection.
    stream.addEventListener("ready", () => queue(queries.keys()));
    stream.addEventListener("invalidate", (event: MessageEvent<string>) => {
      try {
        const payload: { topics?: unknown } | null = JSON.parse(event.data);
        const received = payload?.topics;

        if (Array.isArray(received))
          queue(Array.from(queries.keys()).filter((topic) => received.includes(topic)));
      } catch {
        // Ignore malformed frames.
      }
    });
    stream.onerror = checkSession;

    return () => {
      clearTimeout(timer);
      stream.close();
    };
  }, [client, enabled]);
}
