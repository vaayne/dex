import { sessionKey } from "./recent-sessions";
import { format, isToday } from "date-fns";
import type {
  Bot,
  BoardAttentionSession,
  Session,
  SessionActivity,
  SessionList,
  WorkPage,
} from "../api/generated/types.gen";

const STALLED_IDLE_MS = 5 * 60 * 1000;
const STALLED_TOOL_MS = 30 * 60 * 1000;

export function isEventSession(session: { channel: string } | undefined) {
  return session?.channel === "event";
}

export function sessionKind(session: Pick<Session, "channel" | "main">) {
  if (session.main) return "Main";

  if (isEventSession(session)) return "Event";

  if (session.channel === "web") return "Session";

  if (session.channel === "automation") return "Automation";

  return "Channel";
}

/** The bot in the route of a session. A child in another bot names it, so its list row opens there. */
export function sessionBotId(session: Pick<Session, "botId">, botId: string) {
  return session.botId ?? botId;
}

/**
 * Who started a child session. A parent in another bot has no title in this bot's list, so the
 * name of that bot stands for it. A child that runs in another bot adds the name of that bot.
 */
function startedBy(
  session: Pick<Session, "parentId" | "parentBotName" | "botName">,
  parentTitle: string | undefined,
) {
  if (session.parentId === undefined) return undefined;

  const parent = [parentTitle, session.parentBotName].filter(Boolean).join(" · ") || "a session";

  return session.botName ? `${parent} · ${session.botName}` : parent;
}

/**
 * The name that a child row shows after "Started by". Main is not in the session list, so only its
 * ID says Main. A parent keeps its title.
 */
export function parentName(
  session: Pick<Session, "parentId" | "parentBotName" | "botName">,
  mainId: number | undefined,
  all: Pick<Session, "id" | "title">[],
) {
  if (session.parentId === undefined) return undefined;

  const parent = all.find((item) => item.id === session.parentId);

  const title =
    session.parentId === mainId ? "Main" : parent === undefined ? undefined : parent.title || "New session";

  return startedBy(session, title);
}

export type SessionState = SessionActivity["state"] | "stalled";

type NavigationState = Pick<Session, "busy" | "activity" | "lastActivityAt" | "toolStartedAt"> &
  Partial<Pick<BoardAttentionSession, "state" | "stalledAt">> & {
    question?: { id: string; status?: string };
  };

export const sessionStateName: Record<SessionState, string> = {
  attention: "Needs you",
  stalled: "Stalled",
  offline: "Offline",
  running: "Running",
  queued: "Queued",
  done: "Done",
  failed: "Failed",
  idle: "Idle",
};

const priority: Record<SessionState, number> = {
  attention: 0,
  stalled: 1,
  offline: 2,
  running: 3,
  queued: 4,
  done: 5,
  failed: 5,
  idle: 6,
};

export function sessionState(session: NavigationState, now: number): SessionState {
  const state = session.activity?.state ?? session.state;

  if (state === "running") {
    const deadline = session.activity?.stalledAt ?? session.stalledAt;
    const stalled = deadline !== undefined ? now >= deadline : !session.activity && isStalled(session, now);

    return stalled ? "stalled" : "running";
  }

  if (state) return state;

  // An older list has no admission or unread state. Do not call a quiet row Done.

  if (session.question?.status === "open") return "attention";

  return isStalled(session, now) ? "stalled" : session.busy ? "running" : "idle";
}

export function sortSessions<T extends NavigationState & { id: number; updatedAt?: number }>(
  sessions: T[],
  now: number,
) {
  return sessions.toSorted(
    (a, b) =>
      priority[sessionState(a, now)] - priority[sessionState(b, now)] ||
      (b.updatedAt ?? 0) - (a.updatedAt ?? 0) ||
      b.id - a.id,
  );
}

export function refreshRunningSessions(query: {
  state: { data: SessionList | WorkPage | undefined };
}): number | false {
  const { data } = query.state;

  if (!data) return false;

  // Tool activity can move the stall deadline without a change of state.
  const running = (session?: Session) => session?.activity?.state === "running";

  const live =
    "sessions" in data
      ? data.sessions.some(running)
      : [data.pinned, data.needs, data.active, data.recent].some((group) =>
          group.some(
            ({ root, children }) => running(root.session) || children.some((child) => running(child.session)),
          ),
        );

  return live ? 30_000 : false;
}

export function sessionTime(at: number) {
  return format(at, isToday(at) ? "HH:mm" : "d MMM, HH:mm");
}

export function formatDuration(ms: number) {
  const seconds = Math.floor(ms / 1000);

  if (seconds < 60) return `${seconds} s`;
  const minutes = Math.floor(seconds / 60);

  if (minutes < 60) return `${minutes} min ${seconds % 60} s`;

  return `${Math.floor(minutes / 60)} h ${minutes % 60} min`;
}

/**
 * A busy session that shows no sign of work. The list sets the activity fields only while the
 * session is busy.
 */
export function isStalled(
  session: Pick<Session, "busy" | "lastActivityAt" | "toolStartedAt">,
  now = Date.now(),
) {
  if (!session.busy) return false;

  if (session.toolStartedAt !== undefined && now - session.toolStartedAt > STALLED_TOOL_MS) return true;

  // A busy session with no active tool can be waiting on a broken provider after five minutes.
  return (
    session.toolStartedAt === undefined &&
    session.lastActivityAt !== undefined &&
    now - session.lastActivityAt > STALLED_IDLE_MS
  );
}

export function indexSessions(bots: Pick<Bot, "id">[], lists: (Session[] | undefined)[]) {
  const byKey = new Map<string, { session: Session & { botId: string }; sources: Set<string> }>();

  for (const [index, bot] of bots.entries()) {
    const source = bot.id!;

    for (const item of lists[index] ?? []) {
      const botId = sessionBotId(item, source);
      const key = sessionKey({ botId, id: item.id });
      const existing = byKey.get(key);

      if (existing) {
        existing.sources.add(source);

        if (source === botId) existing.session = { ...item, botId };
      } else byKey.set(key, { session: { ...item, botId }, sources: new Set([source]) });
    }
  }

  return byKey;
}
