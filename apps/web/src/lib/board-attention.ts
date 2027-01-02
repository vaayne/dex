import { getBoardAttentionOptions, listHeldEventsOptions } from "../api/generated/@tanstack/react-query.gen";
import { sessionState } from "./sessions";
import type { BoardAttention, BoardAttentionSession, HeldEvent } from "../api/generated/types.gen";

export function boardAttentionOptions(mainPreviews = false) {
  const options = getBoardAttentionOptions(mainPreviews ? { query: { mainPreviews: true } } : undefined);

  return {
    ...options,
    refetchInterval: (query: { state: { data: BoardAttention | undefined } }) =>
      query.state.data?.sessions.some((session) => session.busy) ? 30_000 : (false as const),
  };
}

export const heldEventsOptions = listHeldEventsOptions;

/**
 * The one "Needs you" list: work that cannot move until the Owner acts. The sidebar badge, the
 * app icon badge, the Activity pill, and the Board section all show `count`.
 *
 * The server counts open questions, Tasks that need attention, Automation setup and unhandled
 * failures, and held events. Reading a result does not resolve a failure.
 */
export type AttentionTaskScope = {
  keys: ReadonlySet<string>;
  projectFiltered: boolean;
};

export function attentionItems(
  attention: BoardAttention | undefined,
  heldEvents?: { events: HeldEvent[]; total: number },
  bot?: string,
  taskScope?: AttentionTaskScope,
) {
  const matchSessionOrRun = (item: { botId: string; taskKey?: string }) => {
    if (taskScope) {
      if (item.taskKey) return taskScope.keys.has(item.taskKey);

      return !taskScope.projectFiltered && (!bot || item.botId === bot);
    }

    return !bot || item.botId === bot;
  };

  const sessions = (attention?.sessions ?? []).filter(matchSessionOrRun);

  const questions = sessions.flatMap((session) =>
    session.question ? [{ session, question: session.question }] : [],
  );

  const results = (attention?.results ?? []).filter(matchSessionOrRun);

  const setup = (attention?.automations ?? []).filter(
    (item) => item.setup && !taskScope?.projectFiltered && (!bot || item.botId === bot),
  );

  const taskAttention = (attention?.taskAttention ?? []).filter((item) =>
    taskScope ? taskScope.keys.has(item.key) : !bot || item.assigneeBotId === bot,
  );

  // A held event has no Bot or Project until the Owner attaches it.
  const held = bot || taskScope?.projectFiltered ? undefined : heldEvents;

  return {
    questions,
    results,
    setup,
    taskAttention,
    held,
    count:
      (!bot && !taskScope?.projectFiltered ? attention?.attentionCount : undefined) ??
      questions.length + setup.length + taskAttention.length + (held?.total ?? 0),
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

/**
 * The Bot row status dot reflects only the Bot's Main session: needs when Main waits for the
 * Owner, asks a question, or is stalled; working while Main runs or queues input. Child sessions,
 * Tasks, and Automations never light it.
 */
export function botStatus(botId: string, attention: BoardAttention | undefined, now = Date.now()): BotStatus {
  const mainSessions = (attention?.sessions ?? []).filter(
    (session) => session.botId === botId && session.main,
  );

  const states = mainSessions.map((session) => ({ session, state: sessionState(session, now) }));

  if (states.some(({ session, state }) => session.question || state === "attention" || state === "stalled")) {
    return "needs";
  }

  if (states.some(({ state }) => state === "running" || state === "queued")) return "working";

  return undefined;
}
