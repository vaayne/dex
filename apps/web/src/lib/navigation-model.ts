import { createContext, useContext, useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { getSettingsOptions, listBotsOptions } from "../api/generated/@tanstack/react-query.gen";
import type { BoardAttention, Bot } from "../api/generated/types.gen";
import { activity } from "./activity";
import { attentionItems, boardAttentionOptions, botStatus, heldEventsOptions } from "./board-attention";
import { useNow } from "./clock";
import { useRecentSessions, type RecentSession } from "./recent-sessions";

export function buildNavigationModel<T extends Pick<Bot, "id" | "settingsReadOnly">>(input: {
  bots: T[];
  board?: BoardAttention;
  visits: RecentSession[];
  now: number;
}) {
  const { bots, board, visits, now } = input;
  const groups = activity(board, now, visits);
  const visibleBots = bots.filter((bot) => !bot.settingsReadOnly);

  const model = {
    bots: visibleBots.map(({ id }) => ({
      id: id!,
      status: botStatus(id!, board, now),
      unread: groups.status.filter((row) => row.botId === id && (row.unread || row.state === "attention"))
        .length,
    })),
  };

  return { model, groups, visibleBots };
}

export function useNavigationModel() {
  const bots = useQuery(listBotsOptions());
  const board = useQuery(boardAttentionOptions());
  const held = useQuery(heldEventsOptions());
  const settings = useQuery(getSettingsOptions());
  const now = useNow();
  const visits = useRecentSessions();
  const { count: attention } = attentionItems(board.data, held.data);
  const errors = settings.data?.providers.filter((p) => p.error).length ?? 0;

  const { model, groups, visibleBots } = useMemo(
    () => buildNavigationModel({ bots: bots.data?.bots ?? [], board: board.data, visits, now }),
    [bots.data, board.data, visits, now],
  );

  return { model, groups, visibleBots, bots, attention, errors };
}

export const NavigationContext = createContext<ReturnType<typeof useNavigationModel> | null>(null);
export const useNavigation = () => useContext(NavigationContext)!;
