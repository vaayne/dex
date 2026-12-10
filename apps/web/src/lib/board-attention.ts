import { getBoardAttentionOptions, listHeldEventsOptions } from "../api/generated/@tanstack/react-query.gen";
import { ago } from "./automations";
import { isStalled } from "./sessions";
import type {
  BotActivity,
  BoardAttention,
  BoardAttentionSession,
  HeldEvent,
} from "../api/generated/types.gen";

export const boardAttentionOptions = getBoardAttentionOptions;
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

  const results = (attention?.results ?? []).filter(forBot);
  const setup = (attention?.automations ?? []).filter((item) => item.setup && forBot(item));
  const taskReviews = (attention?.taskReviews ?? []).filter((item) => !bot || item.assigneeBotId === bot);
  // A held event has no Bot until the Owner attaches it. Blocked Tasks have their own section.
  const held = bot ? undefined : heldEvents;
  const needsYouCount = questions.length + setup.length + taskReviews.length + (held?.total ?? 0);

  return {
    questions,
    results,
    setup,
    taskReviews,
    held,
    needsYouCount,
    count: needsYouCount + results.length,
    working: sessions.some((session) => session.busy),
  };
}

/**
 * Sessions under a Bot in the wide sidebar: questions first, then the others, newest first. A Session
 * keeps its place when its state changes. Main has its own row.
 */
export function sidebarSessions(
  attention: BoardAttention | undefined,
  botId: string,
): BoardAttentionSession[] {
  const sessions = (attention?.sessions ?? [])
    .filter((session) => session.botId === botId && !session.main)
    .sort((a, b) => b.id - a.id);

  return [
    ...sessions.filter((session) => session.state === "attention"),
    ...sessions.filter((session) => session.state !== "attention"),
  ];
}

/** A sidebar state. Stalled is a running Session without recent activity. */
export type SidebarState = BoardAttentionSession["state"] | "stalled";

export const sidebarStateName: Record<SidebarState, string> = {
  attention: "Needs you",
  running: "Running",
  stalled: "Stalled",
  queued: "Queued",
  offline: "Runner offline",
  done: "Done",
  failed: "Failed",
};

/** The state and the short text of a sidebar Session row at time now. */
export function sidebarStatus(session: BoardAttentionSession, now: number) {
  const state: SidebarState =
    session.state === "running" && isStalled(session, now) ? "stalled" : session.state;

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
