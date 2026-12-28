import { format, isSameDay, subDays } from "date-fns";
import type { BoardAttentionTaskReview, Session, TaskSummary } from "../api/generated/types.gen";
import type { StatusBadgeStatus, StatusBadgeTone } from "../components/ui/status-badge";
import type { RecentSession } from "./recent-sessions";
import { isEventSession, sessionBotId, sessionState, type SessionState } from "./sessions";

export type SwitcherSession = Session & { botId: string };

export const switcherKey = (session: Pick<SwitcherSession, "botId" | "id">) =>
  `${session.botId}:${session.id}`;

/**
 * The selected Bot's complete Session list, without duplicate cross-Bot children. The list keeps
 * a Session even when its state changes, so a finished run updates in place instead of vanishing.
 */
export function switcherSessions(botId: string, sessions: readonly Session[]): SwitcherSession[] {
  return mergeSwitcherSessions([{ botId, sessions }]);
}

export function mergeSwitcherSessions(lists: readonly { botId: string; sessions: readonly Session[] }[]) {
  const unique = new Map<string, SwitcherSession>();

  for (const { botId, sessions } of lists) {
    for (const session of sessions) {
      if (isEventSession(session)) continue;

      const owner = sessionBotId(session, botId);

      const target = {
        ...session,
        botId: owner,
        parentBotId: session.parentId === undefined ? undefined : (session.parentBotId ?? botId),
      };

      const key = switcherKey(target);

      // Both the parent and execution Bot can list a child. Use the execution Bot's state.
      if (!unique.has(key) || owner === botId) unique.set(key, target);
    }
  }

  return [...unique.values()];
}

function compareSessions(a: SwitcherSession, b: SwitcherSession) {
  return b.updatedAt - a.updatedAt || b.id - a.id || a.botId.localeCompare(b.botId);
}

export function switcherSessionState(session: Session, now: number): SessionState {
  return sessionState(session, now);
}

export function switcherUnread(row: SwitcherSession, state: SessionState, recent: ReadonlySet<string>) {
  return state === "done" && recent.has(switcherKey(row));
}

export type SwitcherStatusMeta = {
  label: string;
  badgeStatus: StatusBadgeStatus;
  tone: StatusBadgeTone;
  beacon?: "running" | "review" | "error" | "notice";
  priority: number;
};

export type SwitcherTaskAttentionKind = "needs_attention" | "in_review";

/**
 * Maps active Task keys to their distinct owner-attention state (`needs_attention` vs `in_review`).
 * Falls back to `needs_attention` (generic "Needs you") for `boardAttention.taskAttention` entries
 * before the open Task list loads, so a `needs_attention` Task is never mislabeled as `In review`.
 */
export function switcherTaskAttentionMap(
  tasks: readonly Pick<TaskSummary, "key" | "status" | "workState">[] | undefined,
  boardAttention: readonly Pick<BoardAttentionTaskReview, "key">[] | undefined,
): Map<string, SwitcherTaskAttentionKind> {
  const map = new Map<string, SwitcherTaskAttentionKind>();

  for (const task of tasks ?? []) {
    if (task.status === "in_review") {
      map.set(task.key, "in_review");
    } else if (task.status === "in_progress" && task.workState === "needs_attention") {
      map.set(task.key, "needs_attention");
    }
  }

  for (const item of boardAttention ?? []) {
    if (!map.has(item.key)) map.set(item.key, "needs_attention");
  }

  return map;
}

/**
 * Classifies a session's active signal for Board and keyboard cycling. Returns undefined for quiet
 * history rows so completed work stays visually understated.
 */
export function switcherRowStatus(
  row: SwitcherSession,
  state: SessionState,
  unread: boolean,
  attentionTasks?: ReadonlyMap<string, SwitcherTaskAttentionKind>,
): SwitcherStatusMeta | undefined {
  if (state === "attention") {
    return {
      label: "Needs you",
      badgeStatus: "needs_attention",
      tone: "notice",
      beacon: "review",
      priority: 0,
    };
  }

  const taskAttention = row.taskKey ? attentionTasks?.get(row.taskKey) : undefined;

  if (taskAttention === "needs_attention" && (state === "idle" || state === "done" || state === "failed")) {
    return {
      label: "Needs you",
      badgeStatus: "needs_attention",
      tone: "notice",
      beacon: "review",
      priority: 0,
    };
  }

  if (state === "running") {
    return {
      label: "Running",
      badgeStatus: "working",
      tone: "accent",
      beacon: "running",
      priority: 1,
    };
  }

  if (taskAttention === "in_review" && (state === "idle" || state === "done")) {
    return {
      label: "In review",
      badgeStatus: "in_review",
      tone: "notice",
      beacon: "review",
      priority: 1,
    };
  }

  if (state === "stalled") {
    return {
      label: "Stalled",
      badgeStatus: "needs_attention",
      tone: "notice",
      beacon: "review",
      priority: 2,
    };
  }

  if (state === "queued") {
    return {
      label: "Queued",
      badgeStatus: "queued",
      tone: "neutral",
      beacon: "running",
      priority: 3,
    };
  }

  if (state === "offline") {
    return {
      label: "Offline",
      badgeStatus: "offline",
      tone: "neutral",
      priority: 3,
    };
  }

  if (state === "failed") {
    return {
      label: "Failed",
      badgeStatus: "failed",
      tone: "negative",
      beacon: "error",
      priority: 4,
    };
  }

  if (unread) {
    return {
      label: "Unread",
      badgeStatus: "done",
      tone: "accent",
      beacon: "notice",
      priority: 5,
    };
  }

  return undefined;
}

export function switcherTime(updatedAt: number, now: number) {
  const minutes = Math.floor((now - updatedAt) / 60_000);

  if (minutes < 1) return "Now";

  if (minutes < 60) return `${minutes}m`;

  if (minutes < 24 * 60) return `${Math.floor(minutes / 60)}h`;

  if (isSameDay(updatedAt, subDays(now, 1))) return "Yesterday";

  return format(updatedAt, "MMM d");
}

export type SwitcherCycleTarget = "main" | number;

export type SwitcherCycleSnapshot = {
  botId: string;
  order: SwitcherCycleTarget[];
  index: number;
  expected: SwitcherCycleTarget;
};

/**
 * Builds an ordered list of switch targets strictly inside `botId`:
 * current session first, then recent visits for this Bot (MRU), then active sessions for this Bot,
 * then Main chat (when not already included), then remaining recent sessions by updatedAt.
 */
export function switcherCycleTargets(
  botId: string,
  current: SwitcherCycleTarget,
  recents: readonly RecentSession[],
  sessions: readonly Session[],
  {
    now,
    unreadKeys,
    attentionTasks,
  }: {
    now: number;
    unreadKeys?: ReadonlySet<string>;
    attentionTasks?: ReadonlyMap<string, SwitcherTaskAttentionKind>;
  },
): SwitcherCycleTarget[] {
  const seen = new Set<SwitcherCycleTarget>();
  const order: SwitcherCycleTarget[] = [];

  const add = (target: SwitcherCycleTarget) => {
    if (seen.has(target)) return;
    seen.add(target);
    order.push(target);
  };

  add(current);

  const ownSessions = switcherSessions(botId, sessions).filter(
    (session) => session.botId === botId && !session.main,
  );

  const ownIds = new Set(ownSessions.map((session) => session.id));

  for (const row of recents) {
    if (row.botId !== botId) continue;

    // If the session list is loaded, drop deleted sessions; before it loads, keep known recents.
    if (sessions.length > 0 && !ownIds.has(row.id)) continue;

    add(row.id);
  }

  const activeOwn = ownSessions
    .map((session) => {
      const state = sessionState(session, now);
      const unread = Boolean(unreadKeys && switcherUnread(session, state, unreadKeys));
      const meta = switcherRowStatus(session, state, unread, attentionTasks);

      return meta ? { session, priority: meta.priority } : null;
    })
    .filter((item): item is { session: SwitcherSession; priority: number } => item !== null)
    .toSorted((a, b) => a.priority - b.priority || compareSessions(a.session, b.session));

  for (const { session } of activeOwn) add(session.id);

  add("main");

  for (const session of ownSessions.toSorted(compareSessions)) {
    if (order.length >= 20) break;
    add(session.id);
  }

  return order;
}

/**
 * Steps one slot through the Bot's session cycle using a frozen order snapshot while consecutive
 * shortcuts continue, so recording visits to recents never causes two-session ping-pong.
 */
export function stepSessionCycle(
  snapshot: SwitcherCycleSnapshot | null,
  botId: string,
  current: SwitcherCycleTarget,
  direction: 1 | -1,
  buildOrder: () => SwitcherCycleTarget[],
): { target: SwitcherCycleTarget; next: SwitcherCycleSnapshot } | null {
  const active =
    snapshot && snapshot.botId === botId && snapshot.expected === current && snapshot.order.length > 1
      ? snapshot
      : null;

  const order = active ? active.order : buildOrder();

  if (order.length <= 1) return null;

  const baseIndex = active ? active.index : Math.max(0, order.indexOf(current));
  const nextIndex = (baseIndex + direction + order.length) % order.length;
  const target = order[nextIndex]!;

  return {
    target,
    next: { botId, order, index: nextIndex, expected: target },
  };
}
