import { createBotSession } from "../api/generated/sdk.gen";

export function projectFromFilter(filter?: string | null) {
  return filter && filter !== "none" && filter !== "all" ? filter : "";
}

// HTTP has no ambient Session. Always send the resolved choice, including an explicit clear.
export function openSession({ botId, projectId = "" }: { botId: string; projectId?: string }) {
  return createBotSession({ path: { botId }, body: { projectId }, throwOnError: true });
}
