import type { BoardAttention } from "../api/generated/types.gen";
import { sidebarStatus } from "./board-attention";
import { sessionKey, type RecentSession } from "./recent-sessions";
import { sortSessions } from "./sessions";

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

  const status = sortSessions(
    sessions
      .filter((row) => row.state === "attention" || (!row.main && eligible.has(sessionKey(row))))
      .map((row) => ({ ...row, updatedAt: row.since })),
    now,
  ).map((row) => ({ ...row, ...sidebarStatus(row, now) }));

  const occupied = new Set(status.map(sessionKey));

  const recent = visits
    .filter((row) => !occupied.has(sessionKey(row)) && sessionKey(row) !== current)
    .slice(0, 5)
    .map((row) => ({
      ...row,
      title: titles.get(sessionKey(row))?.trim() || row.title.trim() || "New session",
    }));

  const need = status.filter((row) => row.state === "attention").length;
  const running = status.filter((row) => row.state === "running").length;

  const waiting = status.filter(
    (row) => row.state === "stalled" || row.state === "offline" || row.state === "queued",
  ).length;

  const countUnread = status.filter((row) => row.unread).length;

  const dot = (["failed", "stalled", "offline", "done", "running", "queued"] as const).find((state) =>
    status.some((row) => row.state === state),
  );

  const counts = [
    need && `${need} needs you`,
    running && `${running} running`,
    waiting && `${waiting} waiting`,
    countUnread && `${countUnread} unread`,
  ].filter(Boolean);

  return { status, recent, need, dot, label: counts.length ? `Activity: ${counts.join(", ")}` : "Activity" };
}
