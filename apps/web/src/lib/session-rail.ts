import type { Bot, WorkItem, WorkPage, WorkBranch } from "../api/generated/types.gen";
import { switcherRowStatus, switcherSessionState, type SwitcherSession } from "./session-switcher";
import { sessionDisplayTitle } from "./session-title";

// Persisted preferences and layout thresholds for the desktop Chat session rail.
// The rail lives only in the Web Chat layout. Keep these pure helpers separate so
// the layout component and unit tests share one source of truth.

export const sessionRailStorageKey = "dex-chat-session-rail";

export const sessionRailWidth = 320;
export const sessionRailMinWidth = 280;
const sessionRailMaxWidth = 480;
const widthKey = sessionRailStorageKey + "-width";

export function readSessionRailWidth() {
  try {
    const saved = Number(globalThis.localStorage?.getItem(widthKey));

    if (saved >= sessionRailMinWidth && saved <= sessionRailMaxWidth) return saved;
  } catch {
    // Storage can be blocked in restricted contexts.
  }

  return sessionRailWidth;
}

export function writeSessionRailWidth(width: number) {
  try {
    globalThis.localStorage?.setItem(widthKey, String(width));
  } catch {
    // Keep the in-memory width.
  }
}

// Reserve the actual shell gap and 512px for Chat without overwriting the preferred width.
export function sessionRailLimit(paneWidth: number, gap: number) {
  return Math.min(sessionRailMaxWidth, Math.floor(paneWidth - gap - 512));
}

/** The minimum stage width beside the left sidebar that fits the Chat column and the rail together. */
export const sessionRailMinPaneWidth = 840;

/** Desktop pointer windows may show the rail, independent of the left sidebar. */
export const sessionRailMediaQuery = "(min-width: 1024px) and (pointer: fine)";

export type SessionRailPreference = "open" | "collapsed";

export function parseSessionRailPreference(value: string | null | undefined): SessionRailPreference {
  return value === "collapsed" ? "collapsed" : "open";
}

export function readSessionRailPreference(): SessionRailPreference {
  try {
    return parseSessionRailPreference(globalThis.localStorage?.getItem(sessionRailStorageKey));
  } catch {
    return "open";
  }
}

export function writeSessionRailPreference(preference: SessionRailPreference) {
  try {
    globalThis.localStorage?.setItem(sessionRailStorageKey, preference);
  } catch {
    // Storage can be blocked in restricted contexts. Keep the in-memory choice.
  }
}

export function nextSessionRailPreference(preference: SessionRailPreference): SessionRailPreference {
  return preference === "open" ? "collapsed" : "open";
}

export function sessionRailFits(paneWidth: number) {
  return paneWidth >= sessionRailMinPaneWidth;
}

export function sessionRailMode(desktop: boolean, paneWidth: number) {
  return desktop && sessionRailFits(paneWidth);
}

export function sessionRailVisible({
  desktop,
  paneWidth,
  preference,
  otherPanelOpen = false,
}: {
  desktop: boolean;
  paneWidth: number;
  preference: SessionRailPreference;
  otherPanelOpen?: boolean;
}) {
  return sessionRailMode(desktop, paneWidth) && !otherPanelOpen && preference === "open";
}

export type WorkBot = Bot & { id: string };

export type WorkFilter = {
  bot: string;
  query: string;
  unreadOnly?: boolean;
  limit: number;
  pins: string[];
  expanded: Record<string, boolean>;
};

export const initialWork: WorkFilter = { bot: "", query: "", limit: 5, pins: [], expanded: {} };

export function workLink(row: WorkRow) {
  if (row.session?.main) return { to: "/b/$botId" as const, params: { botId: row.bot.id } };

  if (row.task) return { to: "/board/$taskKey" as const, params: { taskKey: row.task.key } };

  if (row.session)
    return {
      to: "/b/$botId/s/$sessionId" as const,
      params: { botId: row.bot.id, sessionId: String(row.session.id) },
    };

  const result = row.results[0];

  return result?.sessionId
    ? {
        to: "/b/$botId/s/$sessionId" as const,
        params: { botId: row.bot.id, sessionId: String(result.sessionId) },
      }
    : {
        to: "/b/$botId/automations/$automationId" as const,
        params: { botId: row.bot.id, automationId: result.automationId },
      };
}

export function workSessionLink(row: WorkRow) {
  if (!row.task || !row.session) return undefined;

  return {
    to: "/b/$botId/s/$sessionId" as const,
    params: { botId: row.bot.id, sessionId: String(row.session.id) },
  };
}

function workRow(item: WorkItem, bot: WorkBot, now: number, unread: boolean) {
  const { task, key, updatedAt, results = [] } = item;
  const failed = results.some((result) => result.outcome === "failed");
  const session: SwitcherSession | undefined = item.session && { ...item.session, botId: item.botId };
  const state = session && switcherSessionState(session, now);

  const needs = failed || task?.status === "in_review" || task?.needsAttention || state === "attention";

  const status = session && state && switcherRowStatus(session, state, false);
  const active = task?.status === "in_progress" || Boolean(status && state !== "failed");

  const label =
    task?.status === "in_review"
      ? "In review"
      : failed
        ? "Failed"
        : state === "attention"
          ? "Awaiting answer"
          : needs
            ? "Needs you"
            : (status?.label ?? (active ? "In progress" : undefined));

  return {
    key,
    results,
    session,
    task,
    bot,
    needs,
    active,
    label,
    status,
    title:
      task?.title ??
      (session
        ? (needs ? session.question?.text : undefined) || sessionDisplayTitle(session)
        : results[0]?.automationName),
    updatedAt,
    unread: results.some((result) => !result.read) || unread,
  };
}

export type WorkRow = ReturnType<typeof workRow>;

export function workView(bots: WorkBot[], page: WorkPage | undefined, now: number) {
  const owners = new Map(bots.map((bot) => [bot.id, bot]));

  const unreadKeys = new Set(page?.unread.map((item) => `${item.botId}:${item.id}`));

  function row(item: WorkItem, bot: WorkBot) {
    return workRow(item, bot, now, unreadKeys.has(`${item.botId}:${item.session?.id}`));
  }

  function branches(group: WorkBranch[] = []) {
    return group.flatMap(({ root, children }) => {
      const owner = owners.get(root.botId);

      if (!owner) return [];

      const rows = children.flatMap((item) => {
        const bot = owners.get(item.botId);

        return bot ? [row(item, bot)] : [];
      });

      return [{ root: row(root, owner), children: rows }];
    });
  }

  const groups = {
    "Needs you": branches(page?.needs),
    Pinned: branches(page?.pinned),
    "In progress": branches(page?.active),
    Recent: branches(page?.recent),
  };

  const shortcuts = Object.values(groups)
    .flat()
    .slice(0, 9)
    .map((branch) => branch.root);

  const unreadResults = Object.values(groups).flatMap((group) =>
    group.flatMap(({ root, children }) =>
      [root, ...children].flatMap(({ results }) =>
        results.filter((result) => !result.read).map((result) => result.runId),
      ),
    ),
  );

  return {
    groups,
    shortcuts,
    unreadResults,
    attentionCount: page?.attentionCount,
    extra: page?.remaining ?? 0,
    unreadRows: page?.unread ?? [],
  };
}
