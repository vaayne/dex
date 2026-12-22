import { createContext, useContext, useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useRouterState } from "@tanstack/react-router";
import {
  getMainSessionOptions,
  getSettingsOptions,
  listBotsOptions,
  listArtifactsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import type { Bot, Artifact, Session, BoardAttention } from "../api/generated/types.gen";
import { activity } from "./activity";
import { attentionItems, boardAttentionOptions, botStatus, heldEventsOptions } from "./board-attention";
import { useInstructionDrafts, type InstructionDraft } from "./app-state";
import { instructionsDirty } from "./instructions";
import { useNow } from "./clock";
import { sessionKey, useRecentSessions, type RecentSession } from "./recent-sessions";
import { sessionDisplayTitle } from "./session-title";
import { type SessionState, indexSessions, sessionKind, sessionState } from "./sessions";

const navigationItems = ["bots", "board", "integrations", "settings", "sessions"] as const;

const sessionActions = [
  "openSession",
  "openAllSessions",
  "newSession",
  "openArtifacts",
  "openBotSettings",
  "openRunner",
  "openAutomations",
] as const;

type NavigationItem = (typeof navigationItems)[number];

type SessionAction = (typeof sessionActions)[number];

type SessionCommand = "fork" | "compact" | "clear" | "markRead";

type SessionKind = ReturnType<typeof sessionKind>;

type NavigationModel = {
  currentSessionId?: number;
  items: { id: NavigationItem; badge?: number }[];
  bots: {
    id: string;
    name: string;
    avatar?: string;
    unread?: number;
    status?: "needs" | "working";
    automationFailed?: boolean;
    draftDirty?: boolean;
    actions: readonly SessionAction[];
  }[];
  currentBotId?: string;
  artifacts: { id: string; name: string; version: number; botId: string; sessionId: number }[];
  sessionGroups: {
    id: string;
    label: string;
    collapsedByDefault: boolean;
    sessions: {
      sourceBotIds: string[];
      kind: SessionKind;
      actions: SessionCommand[];
      botId: string;
      id: number;
      title: string;
      state: SessionState;
      unread: boolean;
      parentId?: number;
      parentBotId?: string;
      taskKey?: string;
      updatedAt?: number;
    }[];
  }[];
};

type ModelBot = Pick<Bot, "id" | "name" | "avatar" | "activity"> &
  Partial<Pick<Bot, "instructions" | "mainInstructions" | "workInstructions">>;

export function buildNavigationModel(input: {
  bots: ModelBot[];
  drafts?: Record<string, InstructionDraft | null>;
  board?: BoardAttention;
  visits: RecentSession[];
  now: number;
  attention: number;
  errors: number;
  currentBotId?: string;
  sessionId?: number;
  artifacts?: Pick<Artifact, "id" | "name" | "version" | "botId" | "sessionId">[];
  lists?: Session[][];
}) {
  const { bots, drafts, board, visits, now, attention, errors, currentBotId, sessionId, lists } = input;
  const currentKey = sessionId ? currentBotId + ":" + sessionId : undefined;
  const groups = activity(board, now, visits, currentKey);
  const sessionGroups: NavigationModel["sessionGroups"] = [];
  const history = indexSessions(bots, lists ?? []);

  type Row = NavigationModel["sessionGroups"][number]["sessions"][number];

  const rowOf = (
    row: { botId: string; id: number; title: string; main?: boolean },
    state?: SessionState,
    unread = false,
    markRead = false,
  ): Row => {
    const key = sessionKey(row);
    const entry = history.get(key);
    history.delete(key);
    const session = entry?.session;
    const actions: Row["actions"] = [];

    if (session) {
      actions.push("fork");

      if (!session.busy) {
        actions.push("compact");

        if (session.main) actions.push("clear");
      }
    }

    if (markRead) actions.push("markRead");

    const modelRow: Row = {
      botId: row.botId,
      id: row.id,
      title: sessionDisplayTitle(session ?? row),
      state: state ?? (session ? sessionState(session, now) : "idle"),
      unread,
      sourceBotIds: entry ? [...entry.sources] : [row.botId],
      kind: session ? sessionKind(session) : row.main ? "Main" : "Session",
      actions,
    };

    if (session?.parentId !== undefined) modelRow.parentId = session.parentId;

    if (session?.parentBotId) modelRow.parentBotId = session.parentBotId;

    if (session?.taskKey) modelRow.taskKey = session.taskKey;

    if (session) modelRow.updatedAt = session.updatedAt;

    return modelRow;
  };

  for (const [id, label] of [
    ["needs", "Needs you"],
    ["running", "Running"],
    ["unreadDone", "Unread results"],
    ["recent", "Recent"],
  ] as const) {
    const sessions = groups[id].map((row) =>
      rowOf(row, "state" in row ? row.state : undefined, "unread" in row && row.unread, id === "unreadDone"),
    );

    if (sessions.length) sessionGroups.push({ id, label, collapsedByDefault: false, sessions });
  }

  const currentVisit = visits.find(
    (visit) =>
      sessionKey(visit) === currentKey && !groups.status.some((row) => sessionKey(row) === currentKey),
  );

  const remaining = Array.from(history.values())
    .sort((a, b) => b.session.updatedAt - a.session.updatedAt)
    .map(({ session }) => rowOf(session));

  if (remaining.length)
    sessionGroups.push({
      id: "other",
      label: "Other sessions",
      collapsedByDefault: true,
      sessions: remaining,
    });

  const model: NavigationModel = {
    items: [
      { id: "bots" },
      { id: "board", badge: attention },
      { id: "integrations" },
      { id: "settings", badge: errors },
      { id: "sessions" },
    ],
    bots: bots.map((bot) => {
      const status = botStatus(bot.id!, board, now);

      const entry: NavigationModel["bots"][number] = {
        id: bot.id!,
        name: bot.name,
        avatar: bot.avatar,
        unread: groups.status.filter(
          (row) => row.botId === bot.id && (row.unread || row.state === "attention"),
        ).length,
        actions: sessionActions,
      };

      if (status) entry.status = status;

      if (bot.activity?.automationFailed) entry.automationFailed = true;

      if (instructionsDirty(drafts?.[bot.id!] ?? null, bot)) entry.draftDirty = true;

      return entry;
    }),
    currentBotId,
    currentSessionId: sessionId,
    sessionGroups,
    artifacts: sessionId
      ? (input.artifacts ?? []).map(({ id, name, version, botId, sessionId: source }) => ({
          id,
          name,
          version,
          botId,
          sessionId: source,
        }))
      : [],
  };

  return { model, groups, currentVisit };
}

export function useNavigationModel() {
  const path = useRouterState({ select: (state) => state.location.pathname });
  const [, area, id, section, segment] = path.split("/");
  const currentBotId = area === "b" ? id : undefined;
  const botId = currentBotId ?? "";
  const bots = useQuery(listBotsOptions());
  const board = useQuery(boardAttentionOptions());
  const held = useQuery(heldEventsOptions());
  const settings = useQuery(getSettingsOptions());

  const main = useQuery({
    ...getMainSessionOptions({ path: { botId } }),
    enabled: Boolean(botId && !section),
  });

  const sessionId = !botId
    ? undefined
    : !section
      ? main.data?.id
      : section === "s"
        ? Number(segment)
        : undefined;

  const artifacts = useQuery({
    ...listArtifactsOptions({ query: { botId, sessionId: sessionId!, includeDescendants: true } }),
    enabled: Boolean(sessionId),
  });

  const now = useNow();
  const visits = useRecentSessions();
  const drafts = useInstructionDrafts();
  const { count: attention } = attentionItems(board.data, held.data);
  const errors = settings.data?.providers.filter((p) => p.error).length ?? 0;

  const navigation = useMemo(
    () =>
      buildNavigationModel({
        bots: bots.data?.bots ?? [],
        drafts,
        board: board.data,
        visits,
        now,
        attention,
        errors,
        currentBotId,
        sessionId,
        artifacts: artifacts.data?.artifacts,
      }),
    [bots.data, drafts, board.data, visits, now, attention, errors, currentBotId, sessionId, artifacts.data],
  );

  return { ...navigation, bots, board, attention, errors, sessionId, sources: artifacts.data?.artifacts };
}

export const NavigationContext = createContext<ReturnType<typeof useNavigationModel> | null>(null);
export const useNavigation = () => useContext(NavigationContext)!;
