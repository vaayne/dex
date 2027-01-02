import { useEffect } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { markSessionSeenMutation } from "../api/generated/@tanstack/react-query.gen";
import { markSessionSeen } from "../api/generated/sdk.gen";
import { boardAttentionOptions } from "./board-attention";
import { refreshBoardAttention, refreshSessions } from "./queries";

/**
 * Marks an open Session seen when the Board reports an unread result for it and the page is
 * visible. This follows the Board, not the end of the stream, so a result that settles after the
 * stream reports the end does not stay unread while the Owner watches.
 */
export function useMarkSeen(botId: string, sessionId: number, enabled = true, mainPreview = false) {
  const attention = useQuery({ ...boardAttentionOptions(mainPreview), enabled });
  const { mutate } = useMutation(markSessionSeenMutation());

  const unread = mainPreview
    ? attention.data?.mainPreviews?.find((p) => p.botId === botId && p.unread)?.at
    : (attention.data?.sessions ?? []).some(
        (session) =>
          session.botId === botId &&
          session.id === sessionId &&
          (session.state === "done" || session.state === "failed"),
      );

  useEffect(() => {
    if (!enabled || !unread) return;

    const mark = () => {
      if (document.visibilityState === "visible") mutate({ path: { botId, sessionId } });
    };

    mark();
    document.addEventListener("visibilitychange", mark);

    return () => document.removeEventListener("visibilitychange", mark);
  }, [enabled, unread, botId, sessionId, mutate]);
}

/**
 * Marks one or more Sessions seen, then refreshes the lists that show unread
 * state. The rail and the switcher panel share this operation.
 */
export async function markSessionsSeen(
  rows: readonly { botId: string; id: number }[],
  sourceBotIds: readonly string[] = [],
) {
  const result = await Promise.allSettled(
    rows.map((row) => markSessionSeen({ path: { botId: row.botId, sessionId: row.id }, throwOnError: true })),
  );

  await Promise.all([
    refreshBoardAttention(),
    ...[...new Set([...sourceBotIds, ...rows.map((row) => row.botId)])].map((botId) =>
      refreshSessions(botId),
    ),
  ]);

  const failed = result.find((item) => item.status === "rejected");

  if (failed) throw failed.reason;
}
