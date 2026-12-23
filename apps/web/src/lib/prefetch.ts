import type { QueryClient } from "@tanstack/react-query";
import {
  getBotOptions,
  getSessionOptions,
  listSessionsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import type { Session } from "../api/generated/types.gen";
import { queryClient } from "./queries";
import { sessionBotId } from "./sessions";

const HOVER_DELAY_MS = 80;
const hoverTimers = new Map<string, ReturnType<typeof setTimeout>>();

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

export function prefetchBot(botId: string, client: QueryClient = queryClient) {
  if (!botId) return;
  void client.prefetchQuery(getBotOptions({ path: { botId } }));
}

export function prefetchSession(botId: string, sessionId: number, client: QueryClient = queryClient) {
  if (!botId || !Number.isSafeInteger(sessionId) || sessionId <= 0) return;
  void client.prefetchQuery(getSessionOptions({ path: { botId, sessionId } }));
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
