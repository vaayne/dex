import { format, isSameDay, subDays } from "date-fns";
import type { Session } from "../api/generated/types.gen";
import { sessionBotId, sessionState, type SessionState } from "./sessions";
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
  const unique = new Map<string, SwitcherSession>();

  for (const session of sessions) {
    const target = { ...session, botId: sessionBotId(session, botId) };
    const key = switcherKey(target);
    const existing = unique.get(key);

    // The execution Bot's own list entry is the canonical one; keep its newest fields.
    if (!existing || target.botId === botId) unique.set(key, target);
  }

  return [...unique.values()];
}

function compareSessions(a: SwitcherSession, b: SwitcherSession) {
  return b.updatedAt - a.updatedAt || b.id - a.id || a.botId.localeCompare(b.botId);
}

export function matchesSession(session: Session, query: string) {
  const needle = query.trim().toLowerCase();

  if (!needle) return true;

  return (
    sessionDisplayTitle(session).toLowerCase().includes(needle) ||
    (session.taskKey ?? "").toLowerCase().includes(needle)
  );
}

/**
 * Parent/child tree of the selected Bot, ordered by latest activity. A parent outside the list
 * (or in another Bot) returns as a root; search matches title or Task key and returns a flat result
 * list so a deep match is never hidden under a collapsed-looking indent.
 */
export function switcherTree(botId: string, sessions: readonly Session[], query = ""): SwitcherNode[] {
  return buildTree(botId, switcherSessions(botId, sessions), query);
}

function buildTree(botId: string, rows: readonly SwitcherSession[], query: string): SwitcherNode[] {
  const term = query.trim();
  const ordered = rows.toSorted(compareSessions);

  if (term) {
    return ordered.flatMap((session) =>
      matchesSession(session, term) ? [{ session, depth: 0, children: [] }] : [],
    );
  }

  const keys = new Set(ordered.map(switcherKey));
  const children = new Map<string, SwitcherNode[]>();
  const roots: SwitcherNode[] = [];
  const nodes = new Map<string, SwitcherNode>();

  for (const session of ordered) nodes.set(switcherKey(session), { session, depth: 0, children: [] });

  for (const session of ordered) {
    const node = nodes.get(switcherKey(session))!;

    const parentKey =
      session.parentId !== undefined ? `${session.parentBotId ?? botId}:${session.parentId}` : "";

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

export const switcherGroups = ["active", "today", "earlier"] as const;

type SwitcherGroup = (typeof switcherGroups)[number];

export function switcherUnread(row: SwitcherSession, state: SessionState, recent: ReadonlySet<string>) {
  return state === "done" && recent.has(switcherKey(row));
}

export function switcherView(
  botId: string,
  rows: readonly SwitcherSession[],
  {
    query,
    filter,
    now,
    recent,
    current,
  }: {
    query: string;
    filter: SwitcherFilter;
    now: number;
    recent: ReadonlySet<string>;
    current?: string;
  },
) {
  const tree = buildTree(botId, rows, query);

  const groups: Record<SwitcherGroup, SwitcherBranch[]> = { active: [], today: [], earlier: [] };

  if (query.trim()) return { matches: tree, groups };

  for (const root of tree) {
    const descendants = flattenSwitcherTree(root.children);
    const subtree = [root, ...descendants];
    const isTask = subtree.some(({ session }) => !!session.taskKey);
    const unread = subtree.some(({ session }) => switcherUnread(session, sessionState(session, now), recent));

    const active =
      unread ||
      subtree.some(({ session }) => {
        const state = sessionState(session, now);

        return state !== "idle" && state !== "done";
      });

    const updatedAt = subtree.reduce((latest, { session }) => Math.max(latest, session.updatedAt), 0);
    const group = active ? "active" : isSameDay(updatedAt, now) ? "today" : "earlier";

    if (filter === "tasks" && !isTask) continue;

    if (filter === "chats" && isTask && !active) continue;

    groups[group].push({
      root,
      descendants,
      unread,
      expanded: active || subtree.some(({ session }) => switcherKey(session) === current),
      updatedAt,
    });
  }

  for (const name of switcherGroups) groups[name].sort((a, b) => b.updatedAt - a.updatedAt);

  return { matches: [], groups };
}

type SwitcherBranch = {
  root: SwitcherNode;
  descendants: SwitcherNode[];
  unread: boolean;
  expanded: boolean;
  updatedAt: number;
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
