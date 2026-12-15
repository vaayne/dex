import type { BoardAttention, BoardAttentionSession } from "../api/generated/types.gen";
import { sidebarStatus } from "./board-attention";
import { sessionKey, type RecentSession } from "./recent-sessions";
import { sortSessions, type SessionState } from "./sessions";

export type LiveSessionRow = Omit<BoardAttentionSession, "state"> & {
  updatedAt?: number;
  state: SessionState;
  text: string;
  unread: boolean;
};

export type ActivityPill =
  | { tone: "needs"; count: number; text: string }
  | { tone: "running"; count: number; text: string }
  | { tone: "unread"; count: number; text: string }
  | { tone: "idle"; count: 0; text: "" };

const needsStates = new Set<SessionState>(["attention", "failed", "stalled", "offline"]);

export function activity(
  board: BoardAttention | undefined,
  now: number,
  visits: RecentSession[],
  current?: string,
) {
  const eligible = new Map(board?.recent.map((row) => [sessionKey(row), row.title]));
  const sessions = board?.sessions ?? [];
  const titles = new Map(eligible);

  for (const row of sessions) titles.set(sessionKey(row), row.title);

  const projected: LiveSessionRow[] = sortSessions(
    sessions.map((row) => ({ ...row, updatedAt: row.since })),
    now,
  ).map((row) => ({ ...row, ...sidebarStatus(row, now) }));

  // Needs you: ask_user/approval, unread failed, stalled, offline — including penetrated child sessions.
  const needs = projected.filter((row) => needsStates.has(row.state));
  const needsKeys = new Set(needs.map(sessionKey));

  // Running: active work, queued work, or sessions holding active Monitors.
  // Main is represented on its Bot row unless it holds an active Monitor.
  const running = projected.filter(
    (row) =>
      !needsKeys.has(sessionKey(row)) &&
      (!row.main || (row.activeMonitors ?? 0) > 0) &&
      (row.state === "running" || row.state === "queued" || (row.activeMonitors ?? 0) > 0),
  );

  // Unread completions live at the top of Recent with a green dot and one-click mark-read.
  const unreadDone = projected.filter(
    (row) => !row.main && row.state === "done" && eligible.has(sessionKey(row)),
  );

  const status = [...needs, ...running, ...unreadDone];
  const occupied = new Set(status.map(sessionKey));

  const recent = visits
    .filter((row) => !occupied.has(sessionKey(row)) && sessionKey(row) !== current)
    .slice(0, 5)
    .map((row) => ({
      ...row,
      title: titles.get(sessionKey(row))?.trim() || row.title.trim() || "New session",
    }));

  const need = needs.length;

  const pill: ActivityPill =
    needs.length > 0
      ? { tone: "needs", count: needs.length, text: `${needs.length} needs you` }
      : running.length > 0
        ? { tone: "running", count: running.length, text: `${running.length} running` }
        : unreadDone.length > 0
          ? { tone: "unread", count: unreadDone.length, text: `${unreadDone.length} unread` }
          : { tone: "idle", count: 0, text: "" };

  const counts = [
    needs.length && `${needs.length} needs you`,
    running.length && `${running.length} running`,
    unreadDone.length && `${unreadDone.length} unread`,
  ].filter(Boolean);

  return {
    needs,
    running,
    unreadDone,
    status,
    recent,
    need,
    pill,
    label: counts.length ? `Sessions: ${counts.join(", ")}` : "Sessions",
  };
}
