import { useMutation, useMutationState, useQuery } from "@tanstack/react-query";
import { listBotRunnersOptions, setSessionRunnerMutation } from "../api/generated/@tanstack/react-query.gen";
import type { BotRunners, Session } from "../api/generated/types.gen";
import { useBotId } from "../lib/bot-scope";
import { useApp } from "../lib/app-state";
import { errorText, refreshSessions } from "../lib/queries";
import { Select } from "./form";

const saveKey = ["setSessionRunner"];

// Input waits until Dex saves or rejects the new Runner.
export function useRunnerSendBlock(sessionId: number | undefined): string | undefined {
  const states = useMutationState({
    filters: { mutationKey: saveKey },
    select: (m) => {
      // SAFETY: only SessionRunner uses saveKey, and it passes the setSessionRunner options.
      const variables = m.state.variables as { path: { sessionId: number } } | undefined;

      return { sessionId: variables?.path.sessionId, status: m.state.status };
    },
  });

  const latest = states.filter((s) => s.sessionId === sessionId).at(-1);

  if (latest?.status === "pending") return "Saving the Runner…";

  return undefined;
}

export function runnerMoveNotice(from: string, to: string, list: BotRunners["runners"]) {
  if (from === to) return;

  const name = (id: string) => list.find((env) => env.id === id)?.name ?? (id === "local" ? "Local" : id);

  return `Runner changed from ${name(from)} to ${name(to)}. History stayed in this Session. Files and Processes did not move.`;
}

export function SessionRunner({ session, cli }: { session: Session; cli: boolean }) {
  const botId = useBotId();
  const { notify } = useApp();
  const runners = useQuery(listBotRunnersOptions({ path: { botId } }));
  const list = runners.data?.runners ?? [];
  const own = list.find((env) => env.default);
  const selected = session.runnerId ?? "";

  const save = useMutation({
    ...setSessionRunnerMutation(),
    mutationKey: saveKey,
    onSuccess: async (saved) => {
      const defaultId = own?.id ?? "local";
      const notice = runnerMoveNotice(selected || defaultId, saved.runnerId || defaultId, list);

      if (notice) notify(notice);

      await refreshSessions(botId);
    },
  });

  if (cli || session.readOnly) {
    const id = selected || own?.id;
    const name = list.find((env) => env.id === id)?.name;

    return id ? (
      <span
        className="min-w-0 max-w-32 shrink truncate px-1.5 text-xs text-muted-foreground sm:max-w-40"
        title={cli ? `Runner: ${name ?? id}. The CLI model selects the Runner.` : `Runner: ${name ?? id}`}
      >
        {name ?? id}
      </span>
    ) : null;
  }

  if (!runners.data || (list.length < 2 && own?.id === "local" && !selected)) return null;

  return (
    <>
      <Select
        aria-label="Runner"
        className="h-8 w-auto max-w-40 min-w-0 shrink bg-transparent px-1.5 text-xs shadow-none"
        value={selected}
        disabled={save.isPending}
        onChange={(event) =>
          save.mutate({ path: { botId, sessionId: session.id }, body: { runnerId: event.target.value } })
        }
      >
        <option value="">Follow bot ({own?.name ?? "default"})</option>
        {selected && !list.some((env) => env.id === selected) ? (
          <option value={selected} disabled>
            {selected} (removed)
          </option>
        ) : null}
        {list.map((env) => (
          <option key={env.id} value={env.id} disabled={env.status !== "available"}>
            {env.name}
            {env.status === "available" ? "" : ` (${env.status})`}
          </option>
        ))}
      </Select>
      {save.isError ? (
        <span role="alert" className="truncate text-xs text-red">
          {errorText(save.error)}
        </span>
      ) : null}
    </>
  );
}
