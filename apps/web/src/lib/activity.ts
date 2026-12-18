import type { BoardAttention, BoardAttentionSession } from "../api/generated/types.gen";
import { sidebarStatus } from "./board-attention";
import { sessionKey, type RecentSession } from "./recent-sessions";
import { sortSessions, type SessionState } from "./sessions";

export type LiveSessionRow = Omit<BoardAttentionSession, "state"> & {
  updatedAt?: number;
  state: SessionState;
  text: string;
  unread: boolean;
  disambiguator?: string;
};

export type RecentRow = RecentSession & { disambiguator?: string };

export type ActivityPill =
  | { tone: "needs"; count: number; text: string }
  | { tone: "running"; count: number; text: string }
  | { tone: "unread"; count: number; text: string }
  | { tone: "idle"; count: 0; text: "" };

const runningStates = new Set<SessionState>(["running", "queued", "stalled", "offline"]);

export function activity(
  board: BoardAttention | undefined,
  now: number,
  visits: RecentSession[],
  current?: string,
  /** The shared Needs you count from attentionItems. Sessions are only part of it. */
  needsYou?: number,
) {
  const eligible = new Map(board?.recent.map((row) => [sessionKey(row), row.title]));
  const sessions = board?.sessions ?? [];
  const titles = new Map(eligible);

  for (const row of sessions) titles.set(sessionKey(row), row.title);

  const projected: LiveSessionRow[] = sortSessions(
    sessions.map((row) => ({ ...row, updatedAt: row.since })),
    now,
  ).map((row) => ({ ...row, ...sidebarStatus(row, now) }));

  // Needs you: open questions and approvals including penetrated child sessions, and failures.
  // Stalled and offline Sessions are still running.
  const needs = projected.filter((row) => row.state === "attention" || row.state === "failed");
  const needsKeys = new Set(needs.map(sessionKey));

  // Running: active work, queued work, or sessions holding active Monitors.
  // Main is represented on its Bot row unless it holds an active Monitor.
  const running = projected.filter(
    (row) =>
      !needsKeys.has(sessionKey(row)) &&
      (!row.main || (row.activeMonitors ?? 0) > 0) &&
      (runningStates.has(row.state) || (row.activeMonitors ?? 0) > 0),
  );

  // Unread results are finished Sessions the Owner has not read yet.
  // A done Session that still holds active Monitors stays only in Running.
  const runningKeys = new Set(running.map(sessionKey));

  const unreadDone = projected.filter(
    (row) =>
      !runningKeys.has(sessionKey(row)) && !row.main && row.state === "done" && eligible.has(sessionKey(row)),
  );

  const status = [...needs, ...running, ...unreadDone];
  const occupied = new Set(status.map(sessionKey));

  // Recent holds only read visits, capped at five rows. Unread results are their own group.
  const recentLimit = 5;

  const recent: RecentRow[] = visits
    .filter((row) => !occupied.has(sessionKey(row)) && sessionKey(row) !== current)
    .slice(0, recentLimit)
    .map((row) => ({
      ...row,
      title: titles.get(sessionKey(row))?.trim() || row.title.trim() || "New session",
    }));

  // Same-title Sessions on one Bot show #id in the subtitle so each row is distinct.
  const displayTitle = (row: Pick<LiveSessionRow, "id" | "main" | "title">) =>
    row.main ? "Main" : row.title.trim() || `Session #${row.id}`;

  const titleCounts = new Map<string, Map<string, number>>();

  for (const row of [...needs, ...running, ...unreadDone]
    .map((item) => ({ botId: item.botId, title: displayTitle(item) }))
    .concat(recent.map((visit) => ({ botId: visit.botId, title: visit.title })))) {
    const counts = titleCounts.get(row.botId) ?? new Map<string, number>();
    counts.set(row.title, (counts.get(row.title) ?? 0) + 1);
    titleCounts.set(row.botId, counts);
  }

  const duplicated = (botId: string, title: string) => (titleCounts.get(botId)?.get(title) ?? 0) > 1;

  const withDisambiguator = (row: LiveSessionRow) =>
    duplicated(row.botId, displayTitle(row)) ? { ...row, disambiguator: `#${row.id}` } : row;

  const needsRows = needs.map(withDisambiguator);
  const runningRows = running.map(withDisambiguator);
  const unreadRows = unreadDone.map(withDisambiguator);

  const recentRows = recent.map((row) =>
    duplicated(row.botId, row.title) ? { ...row, disambiguator: `#${row.id}` } : row,
  );

  const need = needsYou ?? needs.length;

  const pill: ActivityPill =
    need > 0
      ? { tone: "needs", count: need, text: `${need} needs you` }
      : running.length > 0
        ? { tone: "running", count: running.length, text: `${running.length} running` }
        : unreadDone.length > 0
          ? { tone: "unread", count: unreadDone.length, text: `${unreadDone.length} unread` }
          : { tone: "idle", count: 0, text: "" };

  const counts = [
    need && `${need} needs you`,
    running.length && `${running.length} running`,
    unreadDone.length && `${unreadDone.length} unread`,
  ].filter(Boolean);

  // Tasks awaiting the Owner (in review or needing attention) belong to Needs you.
  // The Board endpoint already filters them; the sidebar shows them beside questions.
  const taskNeeds = board?.taskAttention ?? [];

  return {
    needs: needsRows,
    taskNeeds,
    running: runningRows,
    unreadDone: unreadRows,
    status: [...needsRows, ...runningRows, ...unreadRows],
    recent: recentRows,
    need,
    pill,
    label: counts.length ? `Sessions: ${counts.join(", ")}` : "Sessions",
  };
}
