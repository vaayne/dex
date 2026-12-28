import type { BoardAttention, Bot, TaskSummary } from "../api/generated/types.gen";
import {
  flattenSwitcherTree,
  switcherKey,
  switcherRowStatus,
  switcherSessionState,
  buildTree,
  type SwitcherSession,
} from "./session-switcher";
import { sessionDisplayTitle } from "./session-title";

// Persisted preferences and layout thresholds for the desktop Chat session rail.
// The rail lives only in the Web Chat layout. Keep these pure helpers separate so
// the layout component and unit tests share one source of truth.

export const sessionRailStorageKey = "dex-chat-session-rail";

/** The rail width in CSS pixels. The Chat column keeps at least 512px at the fit threshold. */
export const sessionRailWidth = 320;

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
  more: boolean;
  pins: string[];
  expanded: Record<string, boolean>;
};

export const initialWork: WorkFilter = { bot: "", query: "", more: false, pins: [], expanded: {} };

export function workLink(row: WorkRow) {
  if (row.session && row.task?.status !== "in_review")
    return {
      to: "/b/$botId/s/$sessionId" as const,
      params: { botId: row.bot.id, sessionId: String(row.session.id) },
    };

  return { to: "/board/$taskKey" as const, params: { taskKey: row.task!.key } };
}

function workRow(
  bot: WorkBot,
  session: SwitcherSession | undefined,
  task: TaskSummary | undefined,
  now: number,
  unread: Set<string>,
) {
  const key = task?.key ?? switcherKey(session!);
  const state = session && switcherSessionState(session, now);

  const needs =
    task?.status === "in_review" || task?.workState === "needs_attention" || state === "attention";

  const status = session && state && switcherRowStatus(session, state, false);
  const active = task?.status === "in_progress" || Boolean(status && state !== "failed");

  const label =
    task?.status === "in_review"
      ? "In review"
      : state === "attention"
        ? "Awaiting answer"
        : needs
          ? "Needs you"
          : (status?.label ?? (active ? "In progress" : undefined));

  return {
    key,
    session,
    task,
    bot,
    needs,
    active,
    label,
    status,
    title: task?.title ?? sessionDisplayTitle(session!),
    updatedAt: Math.max(task?.updatedAt ?? 0, session?.updatedAt ?? 0),
    unread: !!session && unread.has(switcherKey(session)),
  };
}

export type WorkRow = ReturnType<typeof workRow>;

type WorkBranch = { root: WorkRow; children: WorkRow[]; updatedAt: number };

export function workView(
  bots: WorkBot[],
  sessions: SwitcherSession[],
  tasks: TaskSummary[],
  board: BoardAttention | undefined,
  filter: WorkFilter,
  now: number,
) {
  const owners = new Map(bots.map((b) => [b.id, b]));

  const unread = new Set(
    board?.sessions.flatMap((s) =>
      !s.main && (s.state === "done" || s.state === "failed") ? [switcherKey(s)] : [],
    ),
  );

  const taskBySession = new Map<string, TaskSummary>();
  const standalone = new Set(tasks);

  for (const task of tasks) {
    const id = task.responsibleSessionId ?? task.previousDeliverySessionId;

    if (!id) continue;
    const key = `${task.assigneeBotId}:${id}`;

    if (task.responsibleSessionId || !taskBySession.has(key)) taskBySession.set(key, task);
  }

  const rows = new Map<string, WorkRow>();
  const term = filter.query.trim().toLowerCase();

  function matches(row: WorkRow) {
    return (
      (!filter.bot || row.bot.id === filter.bot) &&
      [row.title, row.bot.name, row.task?.key, row.session?.title, row.session?.taskKey].some((value) =>
        value?.toLowerCase().includes(term),
      )
    );
  }

  const groups: Record<"Pinned" | "Needs you" | "In progress" | "Recent", WorkBranch[]> = {
    Pinned: [],
    "Needs you": [],
    "In progress": [],
    Recent: [],
  };

  function add(root: WorkRow, children: WorkRow[]) {
    const branch = [root, ...children];

    const group = filter.pins.includes(root.key)
      ? "Pinned"
      : branch.some((r) => r.needs)
        ? "Needs you"
        : branch.some((r) => r.active)
          ? "In progress"
          : "Recent";

    groups[group].push({
      root,
      children,
      updatedAt: branch.reduce((time, r) => Math.max(time, r.updatedAt), 0),
    });
  }

  const visible: SwitcherSession[] = [];

  for (const session of sessions) {
    const id = switcherKey(session);
    const task = taskBySession.get(id);

    if (task) standalone.delete(task);
    const bot = owners.get(session.botId);

    if (!bot || session.main) continue;
    const row = workRow(bot, session, task, now, unread);

    if (!matches(row)) continue;
    rows.set(id, row);
    visible.push(term || filter.pins.includes(row.key) ? { ...session, parentId: undefined } : session);
  }

  for (const node of buildTree(visible, "")) {
    add(
      rows.get(switcherKey(node.session))!,
      flattenSwitcherTree(node.children).map((child) => rows.get(switcherKey(child.session))!),
    );
  }

  for (const task of standalone) {
    const bot = owners.get(task.assigneeBotId);

    if (!bot) continue;
    const row = workRow(bot, undefined, task, now, unread);

    if (matches(row)) add(row, []);
  }

  for (const group of Object.values(groups))
    group.sort((a, b) => b.updatedAt - a.updatedAt || a.root.key.localeCompare(b.root.key));
  const extra = term ? 0 : Math.max(0, groups.Recent.length - 5);

  if (extra && !filter.more) groups.Recent = groups.Recent.slice(0, 5);

  const shortcuts = Object.values(groups)
    .flat()
    .slice(0, 9)
    .map((b) => b.root);

  return {
    groups,
    shortcuts,
    extra,
    unreadRows: [...rows.values()].flatMap((r) => (r.unread ? [r.session!] : [])),
  };
}
