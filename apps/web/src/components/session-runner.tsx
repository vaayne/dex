import { useMutationState } from "@tanstack/react-query";
import { getSessionQueryKey } from "../api/generated/@tanstack/react-query.gen";
import { getSession, setSessionProject, setSessionRunner } from "../api/generated/sdk.gen";
import type { Session, Workdir } from "../api/generated/types.gen";
import { queryClient, refreshSessions } from "../lib/queries";

export const sessionRunnerSaveKey = (sessionId: number | undefined) => ["setSessionRunner", sessionId];

export function useRunnerSendBlock(session?: Session) {
  const latest = useMutationState({
    filters: { mutationKey: sessionRunnerSaveKey(session?.id), exact: true },
    select: (m) => m.state.status,
  }).at(-1);

  if (latest === "pending") return "Saving the location…";

  if (latest === "error") return "Confirm the session location before you send.";

  return undefined;
}

export async function saveSessionLocation(botId: string, session: Session, next: Workdir) {
  const path = { botId, sessionId: session.id };
  const key = getSessionQueryKey({ path });
  const { runnerId, path: cwd } = next;
  const matches = (actual: Session) => (actual.runnerId ?? "") === runnerId && (actual.cwd ?? "") === cwd;

  async function read() {
    const { data } = await getSession({ path, throwOnError: true });
    queryClient.setQueryData(key, data);

    return data;
  }

  // A retry can follow a lost response. Verify the current selection even
  // when the user confirms the original location without a write.
  if (matches(session)) {
    if (!matches(await read())) throw new Error("The location changed. Check it and try again.");

    return;
  }

  try {
    const { data } =
      runnerId === (session.runnerId ?? "")
        ? await setSessionProject({ path, body: { cwd }, throwOnError: true })
        : await setSessionRunner({ path, body: { runnerId, cwd }, throwOnError: true });

    queryClient.setQueryData(key, data);
  } catch (error) {
    if (!matches(await read())) throw error;
  } finally {
    await refreshSessions(botId);
  }
}
