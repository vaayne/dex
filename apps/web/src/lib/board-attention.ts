import { getBoardAttentionOptions, listHeldEventsOptions } from "../api/generated/@tanstack/react-query.gen";
import { sessionState } from "./sessions";
import type {
  BotActivity,
  BoardAttention,
  BoardAttentionSession,
  HeldEvent,
} from "../api/generated/types.gen";

export function boardAttentionOptions() {
  const options = getBoardAttentionOptions();

  return {
    ...options,
    refetchInterval: (query: { state: { data: BoardAttention | undefined } }) =>
      query.state.data?.sessions.some((session) => session.busy) ? 30_000 : (false as const),
  };
}

export const heldEventsOptions = listHeldEventsOptions;

export function attentionItems(
  attention: BoardAttention | undefined,
  heldEvents?: { events: HeldEvent[]; total: number },
  bot?: string,
) {
  const forBot = ({ botId }: { botId: string }) => !bot || botId === bot;
  const sessions = (attention?.sessions ?? []).filter(forBot);

  const questions = sessions.flatMap((session) =>
    session.question ? [{ session, question: session.question }] : [],
  );

  const interactions = sessions.filter((session) => session.state === "attention" && !session.question);
  const results = (attention?.results ?? []).filter(forBot);
  const setup = (attention?.automations ?? []).filter((item) => item.setup && forBot(item));
  const taskReviews = (attention?.taskReviews ?? []).filter((item) => !bot || item.assigneeBotId === bot);
  const taskAttention = (attention?.taskAttention ?? []).filter((item) => !bot || item.assigneeBotId === bot);
  // A held event has no Bot until the Owner attaches it. Blocked Tasks have their own section.
  const held = bot ? undefined : heldEvents;

  const needsYouCount =
    questions.length +
    interactions.length +
    setup.length +
    taskReviews.length +
    taskAttention.length +
    (held?.total ?? 0);

  return {
    questions,
    interactions,
    results,
    setup,
    taskReviews,
    taskAttention,
    held,
    needsYouCount,
    count: needsYouCount + results.length,
    working: sessions.some((session) => session.busy),
  };
}

/** A compact elapsed time for Activity rows: now, 3m, 2h, 1d. */
export function compactAgo(at: number, now: number) {
  const minutes = Math.round((now - at) / 60_000);

  if (minutes < 1) return "now";

  if (minutes < 60) return `${minutes}m`;

  const hours = Math.round(minutes / 60);

  return hours < 24 ? `${hours}h` : `${Math.round(hours / 24)}d`;
}

/** The state and short text of a Session in Activity. */
export function sidebarStatus(session: BoardAttentionSession, now: number) {
  const state = sessionState(session, now);
  const monitors = session.activeMonitors ?? 0;
  const monitorText = `${monitors} ${monitors === 1 ? "monitor" : "monitors"}`;
  const unread = state === "done" || state === "failed";
  const since = session.since === undefined ? "now" : compactAgo(session.since, now);
  // A stalled Session is silent since its oldest tool started, or since its last activity.
  const silent = session.toolStartedAt ?? session.lastActivityAt;

  const text = {
    attention: "Needs you",
    running: !session.busy && monitors > 0 ? monitorText : since === "now" ? "" : since,
    stalled: silent === undefined ? "Stalled" : `Stalled ${compactAgo(silent, now)}`,
    queued: "Queued",
    offline: "Offline",
    done: !session.busy && monitors > 0 ? monitorText : since,
    failed: "Failed",
    idle: "Idle",
  }[state];

  return { state, text, unread };
}

export type BotStatus = "needs" | "working" | undefined;

export function botStatus(
  botId: string,
  attention: BoardAttention | undefined,
  activity: Pick<BotActivity, "activeSessions"> | undefined,
): BotStatus {
  const items = attentionItems(attention, undefined, botId);

  if (items.count) return "needs";

  if (items.working || (activity?.activeSessions ?? 0) > 0) return "working";

  return undefined;
}
