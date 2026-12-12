import { useMutation, useMutationState, useQuery } from "@tanstack/react-query";
import { listBotRunnersOptions, setSessionRunnerMutation } from "../api/generated/@tanstack/react-query.gen";
import type { Session } from "../api/generated/types.gen";
import { useBotId } from "../lib/bot-scope";
import { errorText, refreshSessions } from "../lib/queries";
import { Select } from "./form";

export const sessionRunnerSaveKey = (sessionId: number | undefined) => ["setSessionRunner", sessionId];

// The first message must not start in the old environment while the new Runner is saving.
export function useRunnerSendBlock(session?: Session): string | undefined {
  const latest = useRunnerSave(session?.id);

  if (latest?.status === "pending") return "Saving the Runner…";

  if (session?.runnerEditable && latest?.status === "error")
    return "The Runner was not saved. Choose it again before you send.";

  return undefined;
}

function useRunnerSave(sessionId: number | undefined) {
  return useMutationState({
    filters: { mutationKey: sessionRunnerSaveKey(sessionId), exact: true },
    select: (m) => m.state,
  }).at(-1);
}

export function SessionRunner({
  session,
  botRunnerId,
  pending,
}: {
  session: Session;
  botRunnerId: string;
  pending: boolean;
}) {
  const botId = useBotId();
  const runners = useQuery(listBotRunnersOptions({ path: { botId } }));
  const list = runners.data?.runners ?? [];
  const own = list.find((env) => env.default)?.name ?? (botRunnerId || "Local");
  const selected = session.runnerId ?? "";
  const effective = list.find((env) => env.id === selected)?.name ?? (selected || own);

  const save = useMutation({
    ...setSessionRunnerMutation(),
    mutationKey: sessionRunnerSaveKey(session.id),
    // A first message or fork may lock the Runner while a selection is in flight.
    onSettled: () => refreshSessions(botId),
  });

  const latest = useRunnerSave(session.id);

  return (
    <div className="space-y-1">
      <div className="flex min-w-0 items-center justify-between gap-3">
        <span className="text-xs font-medium">Runner</span>
        {session.runnerEditable ? (
          <Select
            aria-label="Runner"
            className="h-7 w-auto max-w-56 min-w-0 truncate border border-border bg-background px-2 text-xs shadow-none focus-visible:ring-2 focus-visible:ring-ring pointer-coarse:h-11 pointer-coarse:min-w-11"
            value={selected}
            disabled={pending || !runners.data}
            onChange={(event) =>
              save.mutate({ path: { botId, sessionId: session.id }, body: { runnerId: event.target.value } })
            }
          >
            <option value="">Follow bot ({own})</option>
            {selected && !list.some((env) => env.id === selected) ? (
              <option value={selected} disabled>
                {effective}
              </option>
            ) : null}
            {list.map((env) => (
              <option key={env.id} value={env.id} disabled={env.status !== "available"}>
                {env.name}
                {env.status === "available" ? "" : ` (${env.status})`}
              </option>
            ))}
          </Select>
        ) : (
          <span className="min-w-0 truncate text-xs text-muted-foreground" title={effective}>
            {effective}
          </span>
        )}
      </div>
      {!session.runnerEditable ? (
        <p className="text-xs text-muted-foreground">
          The Runner is locked after a session starts or is forked.
        </p>
      ) : latest?.status === "error" ? (
        <p role="alert" className="text-xs text-destructive">
          {errorText(latest.error)}
        </p>
      ) : runners.isError ? (
        <p role="alert" className="text-xs text-destructive">
          {errorText(runners.error)}
        </p>
      ) : null}
    </div>
  );
}
