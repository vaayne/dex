import { defaultFilter } from "cmdk";
import { format, isSameDay, subDays } from "date-fns";
import type { BoardAttentionTaskReview, Session, TaskSummary } from "../api/generated/types.gen";
import type { StatusBadgeStatus, StatusBadgeTone } from "../components/ui/status-badge";
import type { RecentSession } from "./recent-sessions";
import { isEventSession, sessionBotId, sessionState, type SessionState } from "./sessions";
import { sessionDisplayTitle } from "./session-title";

export type SwitcherSession = Session & { botId: string };

export type SwitcherNode = {
  session: SwitcherSession;
  depth: number;
  children: SwitcherNode[];
};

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

function matchesSession(session: Session, query: string) {
  const needle = query.trim().toLowerCase();

  if (!needle) return true;

  return (
    sessionDisplayTitle(session).toLowerCase().includes(needle) ||
    (session.taskKey ?? "").toLowerCase().includes(needle)
  );
}

export function scoreGlobalSession(session: Session, term: string, botName: string) {
  const title = sessionDisplayTitle(session);

  if (title.toLowerCase() === term.toLowerCase()) return 2;

  const score = defaultFilter(title, term, [botName]);

  // Task keys and literal title matches remain searchable even when the fuzzy filter returns zero.
  return score || (matchesSession(session, term) ? Number.MIN_VALUE : 0);
}

/**
 * Parent/child tree of the selected Bot, ordered by latest activity. A parent outside the list
 * (or in another Bot) returns as a root; search matches title or Task key and returns a flat result
 * list so a deep match is never hidden under a collapsed-looking indent.
 */
export function switcherTree(botId: string, sessions: readonly Session[], query = ""): SwitcherNode[] {
  return buildTree(switcherSessions(botId, sessions), query);
}

function buildTree(
  rows: readonly SwitcherSession[],
  query: string,
  score: (session: SwitcherSession, query: string) => number = (session, term) =>
    Number(matchesSession(session, term)),
): SwitcherNode[] {
  const term = query.trim();

  if (term) {
    return rows
      .flatMap((session) => {
        const relevance = score(session, term);

        return relevance > 0 ? [{ session, relevance }] : [];
      })
      .sort((a, b) => b.relevance - a.relevance || compareSessions(a.session, b.session))
      .map(({ session }) => ({ session, depth: 0, children: [] }));
  }

  const ordered = rows.toSorted(compareSessions);
  const keys = new Set(ordered.map(switcherKey));
  const children = new Map<string, SwitcherNode[]>();
  const roots: SwitcherNode[] = [];
  const nodes = new Map<string, SwitcherNode>();

  for (const session of ordered) nodes.set(switcherKey(session), { session, depth: 0, children: [] });

  for (const session of ordered) {
    const node = nodes.get(switcherKey(session))!;

    const parentKey =
      session.parentId !== undefined ? `${session.parentBotId ?? session.botId}:${session.parentId}` : "";

    if (parentKey && keys.has(parentKey) && parentKey !== switcherKey(session)) {
      const bucket = children.get(parentKey) ?? [];
      bucket.push(node);
      children.set(parentKey, bucket);
    } else {
      roots.push(node);
    }
  }

  const place = (node: SwitcherNode, depth: number, seen: Set<string>): SwitcherNode => {
    const key = switcherKey(node.session);
    const keyCycle = seen.has(key);

    seen.add(key);

    const kids = keyCycle
      ? []
      : (children.get(key) ?? []).toSorted((a, b) => compareSessions(a.session, b.session));

    const placed = { ...node, depth, children: kids.map((child) => place(child, depth + 1, new Set(seen))) };

    return placed;
  };

  return roots
    .toSorted((a, b) => compareSessions(a.session, b.session))
    .map((node) => place(node, 0, new Set()));
}

export function flattenSwitcherTree(nodes: readonly SwitcherNode[]): SwitcherNode[] {
  const out: SwitcherNode[] = [];

  for (const node of nodes) {
    out.push(node);
    out.push(...flattenSwitcherTree(node.children));
  }

  return out;
}

export const switcherStatusLabels: Record<SessionState, string> = {
  attention: "Needs you",
  stalled: "Stalled",
  offline: "Offline",
  running: "Running",
  queued: "Queued",
  done: "Done",
  failed: "Failed",
  idle: "Idle",
};

export function switcherSessionState(session: Session, now: number): SessionState {
  return sessionState(session, now);
}

export type SwitcherFilter = "all" | "chats" | "tasks";

export const switcherGroups = ["active", "recent"] as const;

type SwitcherGroup = (typeof switcherGroups)[number];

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
 * Classifies a session's active signal for the Session Switcher. Returns undefined for quiet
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

export function switcherView(
  rows: readonly SwitcherSession[],
  {
    query,
    filter,
    now,
    recent,
    current,
    attentionTasks,
    score,
  }: {
    query: string;
    filter: SwitcherFilter;
    now: number;
    recent: ReadonlySet<string>;
    current?: string;
    score?: (session: SwitcherSession, query: string) => number;
    attentionTasks?: ReadonlyMap<string, SwitcherTaskAttentionKind>;
  },
) {
  const tree = buildTree(rows, query, score);

  const groups: Record<SwitcherGroup, SwitcherBranch[]> = { active: [], recent: [] };

  if (query.trim()) return { matches: tree, groups };

  for (const root of tree) {
    const descendants = flattenSwitcherTree(root.children);
    const subtree = [root, ...descendants];
    const isTask = subtree.some(({ session }) => !!session.taskKey);
    const unread = subtree.some(({ session }) => switcherUnread(session, sessionState(session, now), recent));

    let priority = Number.POSITIVE_INFINITY;

    for (const { session } of subtree) {
      const state = sessionState(session, now);
      const rowUnread = switcherUnread(session, state, recent);
      const meta = switcherRowStatus(session, state, rowUnread, attentionTasks);

      if (meta && meta.priority < priority) priority = meta.priority;
    }

    const active = priority !== Number.POSITIVE_INFINITY;
    const updatedAt = subtree.reduce((latest, { session }) => Math.max(latest, session.updatedAt), 0);
    const group = active ? "active" : "recent";

    if (filter === "tasks" && !isTask) continue;

    if (filter === "chats" && isTask && !active) continue;

    groups[group].push({
      root,
      descendants,
      unread,
      expanded: active || subtree.some(({ session }) => switcherKey(session) === current),
      updatedAt,
      priority,
    });
  }

  groups.active.sort((a, b) => a.priority - b.priority || b.updatedAt - a.updatedAt);
  groups.recent.sort((a, b) => b.updatedAt - a.updatedAt);

  return { matches: [], groups };
}

type SwitcherBranch = {
  root: SwitcherNode;
  descendants: SwitcherNode[];
  unread: boolean;
  expanded: boolean;
  updatedAt: number;
  priority: number;
};

export function switcherTaskKey({ session, depth }: SwitcherNode) {
  return depth === 0 ? session.taskKey : undefined;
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
