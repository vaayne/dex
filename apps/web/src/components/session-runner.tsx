import { skipToken, useQuery } from "@tanstack/react-query";
import { getBotQueryKey, getSessionQueryKey } from "../api/generated/@tanstack/react-query.gen";
import { getBot, getSession, setSessionProject, setSessionRunner } from "../api/generated/sdk.gen";
import type { Error as ApiError, Session, Workdir } from "../api/generated/types.gen";
import { queryClient, refreshSessions } from "../lib/queries";

export const sessionRunnerSaveKey = (sessionId: number) => ["setSessionRunner", sessionId];
const unconfirmedKey = (sessionId: number) => ["unconfirmedLocation", sessionId];

// The Session observes one flag even after the dialog and its mutation expire.
export function useUnconfirmedLocation(sessionId: number) {
  return useQuery<boolean>({ queryKey: unconfirmedKey(sessionId), queryFn: skipToken }).data;
}

export async function saveSessionLocation(
  botId: string,
  session: Session,
  botWorkdir: Workdir,
  next: Workdir,
) {
  const path = { botId, sessionId: session.id };
  const key = getSessionQueryKey({ path });
  const { runnerId, path: cwd } = next;
  const expectedEffectiveRunnerId = runnerId || botWorkdir.runnerId || "local";
  const sameRunner = runnerId === (session.runnerId ?? "");
  const changed = new Error("The location changed. Reopen the location and try again.");

  async function check(actual: Session, exact: boolean, rejection?: ApiError) {
    queryClient.setQueryData(key, actual);

    if (!runnerId || !actual.runnerId) {
      const { data: bot } = await getBot({ path: { botId }, throwOnError: true });
      queryClient.setQueryData(getBotQueryKey({ path: { botId } }), bot);

      if (!runnerId && (bot.workdir.runnerId || "local") !== expectedEffectiveRunnerId) throw changed;

      if (!runnerId && !cwd && bot.workdir.path !== botWorkdir.path) throw changed;
    }

    if (rejection) throw rejection;

    if ((actual.runnerId ?? "") !== runnerId) throw changed;

    // Only a nonempty project can have a different canonical path.
    if ((exact || !cwd || !actual.cwd) && (actual.cwd ?? "") !== cwd) throw changed;
  }

  async function save() {
    if (sameRunner && cwd === (session.cwd ?? "")) {
      const { data } = await getSession({ path, throwOnError: true });

      return check(data, true);
    }

    const result = sameRunner
      ? await setSessionProject({
          path,
          body: { cwd, expectedRunnerId: runnerId, expectedEffectiveRunnerId },
        })
      : await setSessionRunner({ path, body: { runnerId, cwd, expectedEffectiveRunnerId } });

    // A successful write can normalize the path. A lost response requires an exact readback.
    if (result.data) return check(result.data, false);

    const { data } = await getSession({ path, throwOnError: true });

    return check(data, true, result.response ? result.error : undefined);
  }

  try {
    await save();
    queryClient.setQueryData(unconfirmedKey(session.id), false);
  } catch (error) {
    queryClient.setQueryData(unconfirmedKey(session.id), true);
    throw error;
  } finally {
    await refreshSessions(botId);
  }
}
