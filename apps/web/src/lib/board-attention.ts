import { getBoardAttentionOptions, listHeldEventsOptions } from "../api/generated/@tanstack/react-query.gen";
import { ago } from "./automations";
import { sessionState, sessionStateName } from "./sessions";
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
      query.state.data?.sessions.some((session) => session.state === "running") ? 30_000 : (false as const),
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
  // A held event has no Bot until the Owner attaches it. Blocked Tasks have their own section.
  const held = bot ? undefined : heldEvents;

  const needsYouCount =
    questions.length + interactions.length + setup.length + taskReviews.length + (held?.total ?? 0);

  return {
    questions,
    interactions,
    results,
    setup,
    taskReviews,
    held,
    needsYouCount,
    count: needsYouCount + results.length,
    working: sessions.some((session) => session.busy),
  };
}

type SessionLink = Pick<BoardAttentionSession, "id" | "botId" | "title">;

export type SidebarSession =
  | BoardAttentionSession
  | (SessionLink & { state: "idle" })
  | (SessionLink & { state: undefined });

const IDLE_SIDEBAR_AGE_MS = 7 * 24 * 60 * 60 * 1000;

/** Main has its own row; Board already attributes a cross-Bot Session to its owner. */
export function sidebarSessions(
  attention: BoardAttention | undefined,
  botId: string,
  now: number,
  current?: SessionLink,
) {
  const states = new Map<number, BoardAttentionSession>();

  for (const session of attention?.sessions ?? []) {
    if (session.botId === botId && !session.main) states.set(session.id, session);
  }

  const rows: SidebarSession[] = [];
  const cutoff = now - IDLE_SIDEBAR_AGE_MS;

  for (const session of attention?.recent ?? []) {
    if (session.botId !== botId) continue;

    const state = states.get(session.id);

    if (state) rows.push(state);
    else if (session.updatedAt >= cutoff) rows.push({ ...session, state: "idle" });
  }

  rows.sort((a, b) => Number(b.state === "attention") - Number(a.state === "attention") || b.id - a.id);

  if (current?.botId === botId && !rows.some((session) => session.id === current.id))
    rows.push(states.get(current.id) ?? { ...current, state: undefined });

  return rows;
}

export const sidebarStateName = { ...sessionStateName, offline: "Runner offline" };

/** The state and the short text of a sidebar Session row at time now. */
export function sidebarStatus(session: SidebarSession, now: number) {
  if (session.state === undefined) return { state: undefined, text: "", unread: false };

  if (session.state === "idle") return { state: "idle" as const, text: "Idle", unread: false };

  const state = sessionState(session, now);

  const unread = state === "done" || state === "failed";
  const since = session.since === undefined ? "now" : ago(session.since, now);
  // A stalled Session is silent since its oldest tool started, or since its last activity.
  const silent = session.toolStartedAt ?? session.lastActivityAt;

  const text = {
    attention: "Needs you",
    running: since === "now" ? "Running" : since,
    stalled: silent === undefined ? "Stalled" : `Stalled ${ago(silent, now)}`,
    queued: "Queued",
    offline: "Offline",
    done: since === "now" ? "Just now" : `${since} ago`,
    failed: "Failed",
    idle: "Idle",
    archived: "Archived",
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
