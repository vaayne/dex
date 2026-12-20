import { createContext, useContext, useMemo } from "react";
import { useQueries, useQuery } from "@tanstack/react-query";
import { useRouterState } from "@tanstack/react-router";
import {
  getMainSessionOptions,
  getSettingsOptions,
  listBotsOptions,
  listSessionsOptions,
  listArtifactsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import type { Bot, Artifact, Session, BoardAttention } from "../api/generated/types.gen";
import { activity } from "./activity";
import { attentionItems, boardAttentionOptions, heldEventsOptions } from "./board-attention";
import { useNow } from "./clock";
import { sessionActions, type NavigationModel } from "./native-host";
import { sessionKey, useRecentSessions, type RecentSession } from "./recent-sessions";
import { sessionDisplayTitle } from "./session-title";
import { sessionBotId, sessionState, refreshRunningSessions } from "./sessions";

export function buildNavigationModel(input: {
  bots: Bot[];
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
  const { bots, board, visits, now, attention, errors, currentBotId, sessionId, lists } = input;
  const currentKey = sessionId ? currentBotId + ":" + sessionId : undefined;
  const groups = activity(board, now, visits, currentKey);
  const sessionGroups: NavigationModel["sessionGroups"] = [];
  const seen = new Set<string>();

  for (const [id, label] of [
    ["needs", "Needs you"],
    ["running", "Running"],
    ["unreadDone", "Unread results"],
    ["recent", "Recent"],
  ] as const) {
    const sessions = groups[id].map((row) => {
      seen.add(sessionKey(row));

      return {
        botId: row.botId,
        id: row.id,
        title: sessionDisplayTitle(row),
        state: "state" in row ? row.state : ("idle" as const),
        unread: "unread" in row && row.unread,
      };
    });

    if (sessions.length) sessionGroups.push({ id, label, collapsedByDefault: false, sessions });
  }
  // Native All sessions also needs rows outside the activity and recent groups.

  const remaining = lists
    ?.flatMap((list, index) => list.map((row) => ({ ...row, botId: sessionBotId(row, bots[index].id!) })))
    .sort((a, b) => b.updatedAt - a.updatedAt)
    .flatMap((row) => {
      const key = sessionKey(row);

      if (row.main || seen.has(key)) return [];
      seen.add(key);

      return [
        {
          botId: row.botId,
          id: row.id,
          title: sessionDisplayTitle(row),
          state: sessionState(row, now),
          unread: false,
        },
      ];
    });

  if (remaining?.length)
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
    bots: bots.map((bot) => ({
      id: bot.id!,
      name: bot.name,
      avatar: bot.avatar,
      unread: groups.status.filter((row) => row.botId === bot.id && (row.unread || row.state === "attention"))
        .length,
      actions: sessionActions,
    })),
    currentBotId,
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

  const currentVisit = visits.find(
    (visit) => sessionKey(visit) === currentKey && !seen.has(sessionKey(visit)),
  );

  return { model, groups, currentVisit };
}

export function useNavigationModel(embedded: boolean) {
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

  const lists = useQueries({
    queries: (embedded ? (bots.data?.bots ?? []) : []).map((bot) => ({
      ...listSessionsOptions({ path: { botId: bot.id! } }),
      refetchInterval: refreshRunningSessions,
    })),
    combine: (rows) => rows.map((row) => row.data?.sessions ?? []),
  });

  const now = useNow();
  const visits = useRecentSessions();
  const { count: attention } = attentionItems(board.data, held.data);
  const errors = settings.data?.providers.filter((p) => p.error).length ?? 0;

  const navigation = useMemo(
    () =>
      buildNavigationModel({
        bots: bots.data?.bots ?? [],
        board: board.data,
        visits,
        now,
        attention,
        errors,
        currentBotId,
        sessionId,
        artifacts: artifacts.data?.artifacts,
        lists,
      }),
    [bots.data, board.data, visits, now, attention, errors, currentBotId, sessionId, artifacts.data, lists],
  );

  return { ...navigation, bots, board, attention, errors, sessionId, sources: artifacts.data?.artifacts };
}

export const NavigationContext = createContext<ReturnType<typeof useNavigationModel> | null>(null);
export const useNavigation = () => useContext(NavigationContext)!;
