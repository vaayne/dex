import { format, isToday } from "date-fns";
import type {
  BoardAttentionSession,
  Session,
  SessionActivity,
  SessionList,
} from "../api/generated/types.gen";

const STALLED_IDLE_MS = 5 * 60 * 1000;
const STALLED_TOOL_MS = 30 * 60 * 1000;

export function sessionKind(session: Pick<Session, "channel" | "main">) {
  if (session.main) return "Main";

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

  const parent = session.parentBotName ?? parentTitle ?? "a session";

  return session.botName ? `${parent} · ${session.botName}` : parent;
}

/**
 * The name that a child row shows after "Started by". Main is not in the session list, so only its
 * ID says Main. The list must hold archived sessions too: an archived parent keeps its title.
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

type NavigationState = Pick<
  Session,
  "busy" | "activity" | "archivedAt" | "lastActivityAt" | "toolStartedAt"
> &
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
  archived: "Archived",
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
  archived: 7,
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
  if (session.archivedAt !== undefined) return "archived";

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

export function uniqueSessions<T extends { id: number; botId?: string }>(sessions: T[], botId: string) {
  const seen = new Set<string>();

  return sessions.filter((session) => {
    const key = `${sessionBotId(session, botId)}:${session.id}`;

    if (seen.has(key)) return false;
    seen.add(key);

    return true;
  });
}

export function sessionActivitySummary(
  sessions: (NavigationState & { id: number; botId?: string; main: boolean; channel?: Session["channel"] })[],
  botId: string,
  now: number,
) {
  const states = uniqueSessions(sessions, botId)
    .filter((s) => !s.main && s.channel !== "automation")
    .map((s) => sessionState(s, now))
    .filter((state) => priority[state] <= priority.queued);

  const state = states.toSorted((a, b) => priority[a] - priority[b])[0];

  return { state, count: states.filter((item) => item === state).length, total: states.length };
}

export function refreshRunningSessions(query: { state: { data: SessionList | undefined } }): number | false {
  return query.state.data?.sessions.some((session) => session.activity?.state === "running") ? 30_000 : false;
}

export function activeSessionCount(sessions: Session[], botId: string, now: number) {
  return sessionActivitySummary(sessions, botId, now).total;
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
