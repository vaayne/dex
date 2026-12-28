import type { QueryClient } from "@tanstack/react-query";
import { z } from "zod";
import {
  getBotOptions,
  getHealthOptions,
  getSessionOptions,
  getSettingsOptions,
  getSharedIntegrationsOptions,
  getSystemStatusOptions,
  getTaskOptions,
  listArtifactsOptions,
  listBotsOptions,
  listEventSubscriptionsOptions,
  listModelsOptions,
  listPluginsOptions,
  listPromptsOptions,
  listRunnersOptions,
  listSessionsOptions,
  listTasksOptions,
} from "../api/generated/@tanstack/react-query.gen";
import type { Session, TaskList } from "../api/generated/types.gen";
import { boardAttentionOptions, heldEventsOptions } from "./board-attention";
import { queryClient } from "./queries";
import { sessionBotId } from "./sessions";

const HOVER_DELAY_MS = 80;
const WARMUP_INITIAL_DELAY_MS = 1500;
const WARMUP_IDLE_TIMEOUT_MS = 2000;
const WARMUP_SECOND_BATCH_DELAY_MS = 300;
const hoverTimers = new Map<string, ReturnType<typeof setTimeout>>();
const warmedClients = new WeakSet<QueryClient>();

export type SettingsPagePath =
  | "/settings/general"
  | "/settings/providers"
  | "/settings/runners"
  | "/settings/prompts"
  | "/settings/users"
  | "/settings/about";

const connectionSchema = z.object({
  connection: z.object({ saveData: z.boolean().optional() }).optional(),
});

function shouldSkipWarmup(): boolean {
  const nav = globalThis.navigator;

  if (!nav) return false;

  const parsed = connectionSchema.safeParse(nav);

  return parsed.success && parsed.data.connection?.saveData === true;
}

/**
 * Shared getSession query options with list-cache placeholderData for immediate title/chrome
 * display. Callers must check `!query.isPlaceholderData` before trusting confirmed session fields
 * such as runner bindings, SSE authorization, or CLI capabilities.
 */
export function sessionDetailOptions(botId: string, sessionId: number, client: QueryClient = queryClient) {
  return {
    ...getSessionOptions({ path: { botId, sessionId } }),
    placeholderData: (): Session | undefined => {
      const list = client.getQueryData(listSessionsOptions({ path: { botId } }).queryKey);

      return list?.sessions.find((row) => sessionBotId(row, botId) === botId && row.id === sessionId);
    },
  };
}

// A list row can supply a preview, but its revision cannot authorize a detail edit.
export function taskPreview(taskKey: string, client: QueryClient) {
  const lists = client.getQueriesData<TaskList>({ queryKey: [{ _id: "listTasks" }] });

  for (const [, list] of lists) {
    const task = list?.tasks.find((row) => row.key === taskKey);

    if (task) return task;
  }
}

export function prefetchBot(botId: string, client: QueryClient = queryClient) {
  if (!botId) return;
  void client.prefetchQuery(getBotOptions({ path: { botId } }));
}

export function prefetchBots(client: QueryClient = queryClient) {
  void client.prefetchQuery(listBotsOptions());
}

export function prefetchSession(botId: string, sessionId: number, client: QueryClient = queryClient) {
  if (!botId || !Number.isSafeInteger(sessionId) || sessionId <= 0) return;
  void client.prefetchQuery(getSessionOptions({ path: { botId, sessionId } }));
}

export function prefetchBoard(client: QueryClient = queryClient) {
  void client.prefetchQuery(listTasksOptions({ query: { includeClosed: true } }));
  void client.prefetchQuery(boardAttentionOptions());
  void client.prefetchQuery(heldEventsOptions());
}

export function prefetchTask(taskKey: string, client: QueryClient = queryClient) {
  if (!taskKey) return;
  void client.prefetchQuery(getTaskOptions({ path: { taskKey } }));
}

export function prefetchArtifacts(client: QueryClient = queryClient) {
  void client.prefetchQuery(listArtifactsOptions({ query: {} }));
}

export function prefetchIntegrations(client: QueryClient = queryClient) {
  const health = client.getQueryData(getHealthOptions().queryKey);

  if (health && health.manageUsers === undefined) void client.prefetchQuery(listPluginsOptions());
  void client.prefetchQuery(listEventSubscriptionsOptions());
  void client.prefetchQuery(getSharedIntegrationsOptions());
}

export function prefetchSettings(page?: SettingsPagePath, client: QueryClient = queryClient) {
  void client.prefetchQuery(getSettingsOptions());

  if (page === undefined || page === "/settings/general") {
    void client.prefetchQuery(listModelsOptions());
    void client.prefetchQuery(getBotOptions({ path: { botId: "default" } }));
  }

  if (page === "/settings/providers") {
    void client.prefetchQuery(listRunnersOptions());
  }

  if (page === "/settings/runners") {
    void client.prefetchQuery(getHealthOptions());
  }

  if (page === "/settings/prompts") {
    void client.prefetchQuery(listPromptsOptions());
  }

  if (page === "/settings/about") {
    void client.prefetchQuery(getHealthOptions());
    void client.prefetchQuery(getSystemStatusOptions());
  }
}

export function scheduleHoverPrefetch(key: string, run: () => void) {
  cancelHoverPrefetch(key);

  const timer = setTimeout(() => {
    hoverTimers.delete(key);
    run();
  }, HOVER_DELAY_MS);

  hoverTimers.set(key, timer);
}

export function cancelHoverPrefetch(key: string) {
  const timer = hoverTimers.get(key);

  if (timer !== undefined) {
    clearTimeout(timer);
    hoverTimers.delete(key);
  }
}

function scheduleIdle(run: () => void): () => void {
  const idle = globalThis.requestIdleCallback;
  let cancelInner: (() => void) | undefined;

  const startTimer = setTimeout(() => {
    if (idle) {
      const id = idle(run, { timeout: WARMUP_IDLE_TIMEOUT_MS });
      cancelInner = () => globalThis.cancelIdleCallback?.(id);

      return;
    }

    run();
  }, WARMUP_INITIAL_DELAY_MS);

  return () => {
    clearTimeout(startTimer);
    cancelInner?.();
  };
}

/**
 * Warm high-frequency workspace queries and core route JS chunks once per QueryClient
 * during browser idle time after initial load settles. Skips automatically when the
 * user enabled Data Saver.
 */
export function scheduleWorkspaceWarmup(
  client: QueryClient = queryClient,
  options?: { preloadRoutes?: () => void },
): () => void {
  if (warmedClients.has(client) || shouldSkipWarmup()) return () => {};

  let cancelled = false;
  let cancelSecond: (() => void) | undefined;

  const cancelFirst = scheduleIdle(() => {
    if (cancelled) return;

    warmedClients.add(client);
    void client.prefetchQuery(boardAttentionOptions());
    prefetchSettings(undefined, client);
    prefetchSettings("/settings/prompts", client);
    prefetchArtifacts(client);

    const timer = setTimeout(() => {
      if (cancelled) return;

      prefetchIntegrations(client);
      prefetchSettings("/settings/about", client);
      options?.preloadRoutes?.();
    }, WARMUP_SECOND_BATCH_DELAY_MS);

    cancelSecond = () => clearTimeout(timer);
  });

  return () => {
    cancelled = true;
    cancelFirst();
    cancelSecond?.();
  };
}
