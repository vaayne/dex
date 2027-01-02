import { DESKTOP_MEDIA_QUERY } from "./layout";
import type { Bot, WorkItem, WorkPage, WorkBranch, WorkUnread } from "../api/generated/types.gen";
import type { StatusBadgeStatus, StatusBadgeTone } from "../components/ui/status-badge";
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

/** Matches the single structural desktop breakpoint across all platforms. */
export const sessionRailMediaQuery = DESKTOP_MEDIA_QUERY;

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

type TaskStatusMeta = {
  label?: string;
  badgeStatus?: StatusBadgeStatus;
  tone?: StatusBadgeTone;
  beacon?: "running";
  needs: boolean;
  active: boolean;
};

function taskStatusMeta(task: NonNullable<WorkItem["task"]>): TaskStatusMeta {
  if (task.status === "in_review") {
    return { label: "In review", badgeStatus: "in_review", tone: "notice", needs: true, active: false };
  }

  if (task.status === "in_progress") {
    switch (task.workState) {
      case "needs_input":
        return {
          label: "Awaiting answer",
          badgeStatus: "needs_input",
          tone: "accent",
          needs: true,
          active: false,
        };
      case "needs_attention":
        return {
          label: "Needs attention",
          badgeStatus: "failed",
          tone: "negative",
          needs: true,
          active: false,
        };
      case "working":
      case "deciding": {
        const stalled = task.attentionReason === "stalled";

        return {
          label: stalled ? "Running · Stalled" : "Running",
          badgeStatus: stalled ? "needs_attention" : "done",
          tone: stalled ? "notice" : "positive",
          beacon: "running",
          needs: false,
          active: true,
        };
      }

      case "queued":
        return { label: "Queued", badgeStatus: "queued", tone: "neutral", needs: false, active: true };
      case "waiting":
        return { label: "Waiting", badgeStatus: "waiting", tone: "neutral", needs: false, active: true };
      default:
        if (task.needsAttention) {
          return {
            label: "Needs attention",
            badgeStatus: "failed",
            tone: "negative",
            needs: true,
            active: false,
          };
        }

        return {
          label: "Running",
          badgeStatus: "done",
          tone: "positive",
          beacon: "running",
          needs: false,
          active: true,
        };
    }
  }

  if (task.status === "ready") {
    return { label: "Ready", badgeStatus: "ready", tone: "neutral", needs: false, active: false };
  }

  return { needs: false, active: false };
}

function workRow(item: WorkItem, bot: WorkBot, now: number, unread: boolean) {
  const { task, key, updatedAt, results = [] } = item;
  const failed = results.some((result) => result.outcome === "failed");
  const session: SwitcherSession | undefined = item.session && { ...item.session, botId: item.botId };
  const state = session && switcherSessionState(session, now);
  const taskMeta = task ? taskStatusMeta(task) : undefined;
  const sessionStatus = session && state && switcherRowStatus(session, state, false);

  const needs = failed || Boolean(taskMeta?.needs) || state === "attention";

  const active = Boolean(taskMeta?.active) || Boolean(sessionStatus && state !== "failed");

  let label: string | undefined;
  let badgeStatus: StatusBadgeStatus | undefined;
  let badgeTone: StatusBadgeTone | undefined;
  let beacon: "running" | "review" | "error" | "notice" | undefined;

  if (taskMeta?.label) {
    label = taskMeta.label;
    badgeStatus = taskMeta.badgeStatus;
    badgeTone = taskMeta.tone;
    beacon = taskMeta.beacon;
  } else if (failed) {
    label = "Failed";
    badgeStatus = "failed";
    badgeTone = "negative";
    beacon = "error";
  } else if (state === "attention") {
    label = "Awaiting answer";
    badgeStatus = "needs_input";
    badgeTone = "accent";
    beacon = "review";
  } else if (sessionStatus) {
    label = sessionStatus.label;
    badgeStatus = sessionStatus.badgeStatus;
    badgeTone = sessionStatus.tone;
    beacon = sessionStatus.beacon;
  }

  return {
    key,
    results,
    session,
    task,
    bot,
    needs,
    active,
    label,
    badgeStatus,
    badgeTone,
    beacon,
    status: sessionStatus,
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

export type WorkBranchView = {
  root: WorkRow;
  children: WorkRow[];
  unreadItems: WorkUnread[];
  hasUnread: boolean;
};

export function workView(bots: WorkBot[], page: WorkPage | undefined, now: number) {
  const owners = new Map(bots.map((bot) => [bot.id, bot]));

  const unreadByKey = new Map((page?.unread ?? []).map((item) => [`${item.botId}:${item.id}`, item]));

  function row(item: WorkItem, bot: WorkBot) {
    return workRow(item, bot, now, unreadByKey.has(`${item.botId}:${item.session?.id}`));
  }

  function branches(group: WorkBranch[] = []): WorkBranchView[] {
    return group.flatMap(({ root, children }) => {
      const owner = owners.get(root.botId);

      if (!owner) return [];

      const rows = children.flatMap((item) => {
        const bot = owners.get(item.botId);

        return bot ? [row(item, bot)] : [];
      });

      const rootRow = row(root, owner);
      const unreadItems: WorkUnread[] = [];

      for (const candidate of [rootRow, ...rows]) {
        const match = candidate.session
          ? unreadByKey.get(`${candidate.bot.id}:${candidate.session.id}`)
          : undefined;

        if (match) unreadItems.push(match);
      }

      const hasUnread = rootRow.unread || rows.some((child) => child.unread);

      return [{ root: rootRow, children: rows, unreadItems, hasUnread }];
    });
  }

  const recentAll = branches(page?.recent);
  const unreadGroup = recentAll.filter((branch) => branch.hasUnread);
  const recentGroup = recentAll.filter((branch) => !branch.hasUnread);

  const groups = {
    "Needs you": branches(page?.needs),
    Pinned: branches(page?.pinned),
    "In progress": branches(page?.active),
    Unread: unreadGroup,
    Recent: recentGroup,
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
