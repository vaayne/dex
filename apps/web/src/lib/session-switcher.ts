import type { Session } from "../api/generated/types.gen";
import { sessionBotId, sessionState, type SessionState } from "./sessions";
import { sessionDisplayTitle } from "./session-title";

export type SwitcherSession = Session & { botId: string };

export type SwitcherNode = {
  session: SwitcherSession;
  depth: number;
  children: SwitcherNode[];
};

const keyOf = (session: Pick<SwitcherSession, "botId" | "id">) => `${session.botId}:${session.id}`;

/**
 * The selected Bot's complete Session list, without duplicate cross-Bot children. The list keeps
 * a Session even when its state changes, so a finished run updates in place instead of vanishing.
 */
export function switcherSessions(botId: string, sessions: readonly Session[]): SwitcherSession[] {
  const unique = new Map<string, SwitcherSession>();

  for (const session of sessions) {
    const target = { ...session, botId: sessionBotId(session, botId) };
    const key = keyOf(target);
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
  const rows = switcherSessions(botId, sessions);
  const term = query.trim();
  const ordered = rows.toSorted(compareSessions);

  if (term) {
    return ordered
      .filter((session) => matchesSession(session, term))
      .map((session) => ({ session, depth: 0, children: [] }));
  }

  const keys = new Set(ordered.map(keyOf));
  const children = new Map<string, SwitcherNode[]>();
  const roots: SwitcherNode[] = [];
  const nodes = new Map<string, SwitcherNode>();

  for (const session of ordered) nodes.set(keyOf(session), { session, depth: 0, children: [] });

  for (const session of ordered) {
    const node = nodes.get(keyOf(session))!;

    const parentKey =
      session.parentId !== undefined ? `${session.parentBotId ?? botId}:${session.parentId}` : "";

    if (parentKey && keys.has(parentKey) && parentKey !== keyOf(session)) {
      const bucket = children.get(parentKey) ?? [];
      bucket.push(node);
      children.set(parentKey, bucket);
    } else {
      roots.push(node);
    }
  }

  const place = (node: SwitcherNode, depth: number, seen: Set<string>): SwitcherNode => {
    const key = keyOf(node.session);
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
